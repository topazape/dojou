//go:build darwin && arm64

package proxy

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topazape/dojou/internal/adapter/mozc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func testClient(t *testing.T, call func(context.Context, []byte) ([]byte, error)) (*grpc.ClientConn, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dojou-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, cleanup, err := listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	path := listener.Addr().String()
	server := newServer(call)
	t.Cleanup(server.Stop)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient("unix://"+path, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, dir
}

func invoke(conn *grpc.ClientConn, input []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output := new(wrapperspb.BytesValue)
	err := conn.Invoke(ctx, callMethod, wrapperspb.Bytes(input), output)
	return output.Value, err
}

func TestProxy(t *testing.T) {
	input := []byte{0x08, 0x01, 0xa0, 0x06, 0xff, 0x01}
	response := []byte{0x08, 0x02, 0xaa, 0x06, 0x03, 0x00, 0x80, 0xff}
	requests := make(chan []byte, 1)
	conn, dir := testClient(t, func(_ context.Context, b []byte) ([]byte, error) {
		requests <- b
		return response, nil
	})
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "mozc.sock"): 0600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Fatalf("%s has mode %o, want %o", path, info.Mode().Perm(), mode)
		}
	}
	if _, cleanup, err := listen(dir); err == nil {
		cleanup()
		t.Fatal("second listener acquired the same socket")
	}
	got, err := invoke(conn, input)
	if err != nil || !bytes.Equal(got, response) || !bytes.Equal(<-requests, input) {
		t.Fatalf("proxy did not preserve payloads: %v", err)
	}
	if _, err := invoke(conn, nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty request: %v", err)
	}
}

func TestProxyMaxPayload(t *testing.T) {
	conn, _ := testClient(t, func(_ context.Context, input []byte) ([]byte, error) {
		return input, nil
	})
	input := bytes.Repeat([]byte{0x5a}, mozc.MaxPayload)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output := new(wrapperspb.BytesValue)
	err := conn.Invoke(ctx, callMethod, wrapperspb.Bytes(input), output,
		grpc.MaxCallRecvMsgSize(mozc.MaxPayload+16))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input, output.Value) {
		t.Fatal("proxy did not preserve the maximum-size payload")
	}
}

func TestListenRecoversStaleSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dojou-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "mozc.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	_, cleanup, err := listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket after cleanup: %v", err)
	}
}

func TestMozcSessions(t *testing.T) {
	if os.Getenv("DOJOU_TEST_MOZC") != "1" {
		t.Skip("set DOJOU_TEST_MOZC=1 with the Mozc LaunchAgent registered")
	}
	conn, _ := testClient(t, mozc.Call)
	// Field and enum numbers come from Mozc's commands.proto and candidate_window.proto.
	call := func(command, id uint64, key []byte) []byte {
		t.Helper()
		input := appendVarint(nil, 1, command)
		if id != 0 {
			input = appendVarint(input, 2, id)
		}
		if key != nil {
			input = protowire.AppendBytes(protowire.AppendTag(input, 3, protowire.BytesType), key)
		}
		output, err := invoke(conn, input)
		if err != nil {
			t.Fatal(err)
		}
		if code := varintField(t, output, 11); code != 0 {
			t.Fatalf("Mozc error code %d", code)
		}
		return output
	}
	create := func() uint64 {
		id := varintField(t, call(1, 0, nil), 1)
		if id == 0 {
			t.Fatal("Mozc returned an empty session ID")
		}
		return id
	}

	first := create()
	firstDeleted := false
	defer func() {
		if !firstDeleted {
			call(2, first, nil)
		}
	}()
	second := create()
	defer call(2, second, nil)
	if first == second {
		t.Fatal("Mozc returned duplicate session IDs")
	}
	for _, session := range []struct {
		id   uint64
		kana string
	}{{first, "かんじ"}, {second, "にほん"}} {
		key := protowire.AppendString(protowire.AppendTag(nil, 5, protowire.BytesType), session.kana)
		key = appendVarint(appendVarint(key, 7, 1), 9, 1)
		output := call(3, session.id, key)
		if varintField(t, output, 1) != session.id || varintField(t, output, 3) != 1 {
			t.Fatal("Mozc did not consume the input in the requested session")
		}
	}
	convert := func(id uint64, want string) {
		t.Helper()
		output := call(3, id, appendVarint(nil, 3, 4))
		if varintField(t, output, 1) != id || varintField(t, output, 3) != 1 {
			t.Fatal("Mozc did not consume SPACE in the requested session")
		}
		for _, list := range fields(t, output, 14, protowire.BytesType) {
			for _, candidate := range fields(t, list, 2, protowire.BytesType) {
				for _, value := range fields(t, candidate, 4, protowire.BytesType) {
					if string(value) == want {
						return
					}
				}
			}
		}
		t.Fatal("expected candidate missing from Mozc response")
	}
	convert(first, "漢字")
	call(2, first, nil)
	firstDeleted = true
	convert(second, "日本")
}

func appendVarint(b []byte, field protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(b, field, protowire.VarintType), value)
}

func varintField(t *testing.T, b []byte, number protowire.Number) uint64 {
	t.Helper()
	values := fields(t, b, number, protowire.VarintType)
	if len(values) == 0 {
		return 0
	}
	value, _ := protowire.ConsumeVarint(values[len(values)-1])
	return value
}

func fields(t *testing.T, b []byte, number protowire.Number, typ protowire.Type) [][]byte {
	t.Helper()
	var values [][]byte
	for len(b) > 0 {
		n, wireType, tagLen := protowire.ConsumeTag(b)
		if tagLen < 0 {
			t.Fatal(protowire.ParseError(tagLen))
		}
		b = b[tagLen:]
		valueLen := protowire.ConsumeFieldValue(n, wireType, b)
		if valueLen < 0 {
			t.Fatal(protowire.ParseError(valueLen))
		}
		if n == number && wireType == typ {
			value := b[:valueLen]
			if typ == protowire.BytesType {
				value, _ = protowire.ConsumeBytes(value)
			}
			values = append(values, value)
		}
		b = b[valueLen:]
	}
	return values
}
