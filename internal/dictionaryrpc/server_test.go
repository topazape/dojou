//go:build darwin && arm64

package dictionaryrpc

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topazape/dojou/api/dictionaryv1"
	"github.com/topazape/dojou/internal/adapter/mozc"
	"github.com/topazape/dojou/internal/dictionary"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestLocalDictionaryRPC(t *testing.T) {
	uploads := t.TempDir()
	t.Setenv("TMPDIR", uploads)
	lifecycle, stopLifecycle := context.WithCancel(context.Background())
	defer stopLifecycle()
	reloadStarted := make(chan struct{})
	releaseReload := make(chan struct{})
	socketDir, err := os.MkdirTemp("/tmp", "dojou-dict-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socket := filepath.Join(socketDir, "test.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	store := dictionary.Store(filepath.Join(t.TempDir(), "daemon-store"))
	profile := t.TempDir()
	var reloads atomic.Int32
	srv := grpc.NewServer()
	call := func(_ context.Context, request []byte) ([]byte, error) {
		if !bytes.Equal(request, []byte{8, 15}) {
			t.Errorf("unexpected Mozc command: %x", request)
		}
		if reloads.Add(1) == 3 {
			close(reloadStarted)
			<-releaseReload
		}
		return []byte{8, 0}, nil
	}
	Register(lifecycle, srv, store, profile, mozc.ValidateDictionary,
		func(ctx context.Context, entries []dictionary.Entry) error {
			return mozc.SyncDictionary(ctx, profile, entries, call)
		})
	defer srv.Stop()
	defer func() {
		select {
		case <-releaseReload:
		default:
			close(releaseReload)
		}
	}()
	go func() { _ = srv.Serve(listener) }()
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := dictionaryv1.NewDictionaryClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	missingName, err := client.AddLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := missingName.CloseAndRecv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("upload without a name: %v", err)
	}

	upload, err := client.AddLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := upload.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Name{Name: "project"}}); err != nil {
		t.Fatal(err)
	}
	// The complete TSV is over 16 MiB, while each message stays below 4 MiB.
	chunk := bytes.Repeat([]byte("# test padding\n"), 1<<12)
	for size := 0; size <= 16<<20; size += len(chunk) {
		if err := upload.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Tsv{Tsv: chunk}}); err != nil {
			t.Fatal(err)
		}
	}
	word := []byte("どじょう\t土壌\t名詞\n")
	if err := upload.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Tsv{Tsv: word}}); err != nil {
		t.Fatal(err)
	}
	if _, err := upload.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
	empty := &emptypb.Empty{}
	list, err := client.List(ctx, empty)
	if err != nil {
		t.Fatal(err)
	}
	if list.GetDirectory() != string(store) || len(list.GetPackages()) != 1 || list.GetPackages()[0].GetName() != "project" {
		t.Fatalf("unexpected list response: %v", list)
	}
	if _, err := client.Sync(ctx, empty); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(profile, "user_dictionary.db")
	if got, err := os.ReadFile(db); err != nil || !bytes.Contains(got, []byte("土壌")) {
		t.Fatalf("sync did not write the dictionary: %v", err)
	}
	if _, err := client.Remove(ctx, &dictionaryv1.PackageName{Name: "project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Sync(ctx, empty); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(db); err != nil || len(got) != 0 || reloads.Load() != 2 {
		t.Fatalf("unexpected state after deletion: bytes=%d, reloads=%d, err=%v", len(got), reloads.Load(), err)
	}

	// Shutdown cancels an incomplete upload and lets an active sync finish.
	incomplete, err := client.AddLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := incomplete.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Name{Name: "unfinished"}}); err != nil {
		t.Fatal(err)
	}
	for {
		files, err := os.ReadDir(uploads)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("upload handler did not start")
		case <-time.After(time.Millisecond):
		}
	}
	syncDone := make(chan error, 1)
	go func() {
		_, err := client.Sync(ctx, empty)
		syncDone <- err
	}()
	select {
	case <-reloadStarted:
	case <-ctx.Done():
		t.Fatal("sync did not start")
	}

	stopLifecycle()
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	for {
		files, err := os.ReadDir(uploads)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("shutdown did not cancel the upload")
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := incomplete.CloseAndRecv(); status.Code(err) != codes.Canceled {
		t.Fatalf("upload was not canceled: %v", err)
	}
	select {
	case <-stopped:
		t.Fatal("server exited before sync finished")
	default:
	}
	close(releaseReload)
	select {
	case err := <-syncDone:
		if err != nil {
			t.Fatalf("active sync did not complete: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("active sync did not finish")
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("server did not stop")
	}
	if _, err := os.Stat(filepath.Join(string(store), "unfinished.tsv")); !os.IsNotExist(err) {
		t.Fatalf("incomplete upload was stored: %v", err)
	}
}
