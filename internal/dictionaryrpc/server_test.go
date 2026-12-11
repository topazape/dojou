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
	"github.com/topazape/dojou/internal/dictionary"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestLocalDictionaryRPC(t *testing.T) {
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
	Register(srv, store, profile, func(_ context.Context, request []byte) ([]byte, error) {
		if !bytes.Equal(request, []byte{8, 15}) {
			t.Errorf("unexpected Mozc command: %x", request)
		}
		reloads.Add(1)
		return []byte{8, 0}, nil
	})
	defer srv.Stop()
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
}
