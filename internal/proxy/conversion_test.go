//go:build darwin && arm64

package proxy

import (
	"context"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"

	api "github.com/topazape/dojou/api/imev1"
	"github.com/topazape/dojou/internal/adapter/mozc/wire"
	"github.com/topazape/dojou/internal/conversion"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func conversionTestClient(tb testing.TB, call func(context.Context, []byte) ([]byte, error)) *grpc.ClientConn {
	tb.Helper()
	server := newServer(call)
	settings, err := conversion.LoadSettings(filepath.Join(tb.TempDir(), "live-conversion"))
	if err != nil {
		tb.Fatal(err)
	}
	registerConversion(server, call, settings)
	listener := bufconn.Listen(128 * 1024)
	go func() { _ = server.Serve(listener) }()
	tb.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///conversion-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestCommonConversionLifecycle(t *testing.T) {
	var failNext atomic.Bool
	conn := conversionTestClient(t, func(_ context.Context, data []byte) ([]byte, error) {
		input := new(wire.Input)
		if err := proto.Unmarshal(data, input); err != nil {
			return nil, err
		}
		if input.GetType() == wire.Input_SEND_KEY && failNext.Swap(false) {
			return nil, status.Error(codes.DeadlineExceeded, "engine timed out")
		}
		return fakeConversionReply(input)
	})
	ctx := context.Background()
	client := api.NewInputMethodClient(conn)
	settings := api.NewConversionSettingsClient(conn)
	if setting, err := settings.Get(ctx, &emptypb.Empty{}); err != nil || setting.Enabled != nil {
		t.Fatalf("initial settings = %v, %v", setting, err)
	}
	for _, initializeOnly := range []bool{false, true} {
		setting, err := settings.Set(ctx, &api.LiveConversionSetting{Enabled: proto.Bool(!initializeOnly), InitializeOnly: initializeOnly})
		if err != nil || !setting.GetEnabled() {
			t.Fatalf("settings = %v, %v", setting, err)
		}
	}
	open := func() uint64 {
		t.Helper()
		value, err := client.Open(ctx, &emptypb.Empty{})
		if err != nil {
			t.Fatal(err)
		}
		return value.Id
	}
	apply := func(id uint64) (*api.ApplyResponse, error) {
		return client.Apply(ctx, testKeyRequest(id))
	}
	oldID, currentID := open(), open()
	if _, err := client.Close(ctx, &api.InputContext{Id: oldID}); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(oldID); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("old context: %v", err)
	}
	response, err := apply(currentID)
	if err != nil || response.GetDisplay().GetRevision() != 1 {
		t.Fatalf("current context: %v, %v", response, err)
	}
	stale := &api.ApplyRequest{
		ContextId: currentID,
		Input:     &api.ApplyRequest_AcceptCandidate{AcceptCandidate: &api.AcceptCandidate{Revision: 0}},
	}
	if _, err := client.Apply(ctx, stale); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale candidate: %v", err)
	}
	reset := &api.ApplyRequest{ContextId: currentID, Input: &api.ApplyRequest_Reset_{Reset_: &emptypb.Empty{}}}
	response, err = client.Apply(ctx, reset)
	if err != nil || response.GetDisplay().GetRevision() != 2 || response.GetDisplay().GetPreedit() != nil ||
		len(response.GetCommittedText()) != 0 {
		t.Fatalf("reset: %v, %v", response, err)
	}
	// Verify a failed operation invalidates the context, and a new context can be opened.
	failNext.Store(true)
	if _, err := apply(currentID); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("timeout: %v", err)
	}
	if _, err := apply(currentID); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("timed-out context: %v", err)
	}
	if _, err := apply(open()); err != nil {
		t.Fatal(err)
	}
}

func fakeConversionReply(input *wire.Input) ([]byte, error) {
	id := input.GetId()
	if input.GetType() == wire.Input_CREATE_SESSION {
		id = 42
	}
	out := &wire.Output{Id: proto.Uint64(id), Consumed: proto.Bool(true)}
	if input.GetType() == wire.Input_SEND_KEY {
		out.Preedit = &wire.Preedit{
			Cursor: proto.Uint32(1),
			Segment: []*wire.Preedit_Segment{{
				Annotation: wire.Preedit_Segment_UNDERLINE.Enum(), Value: proto.String("あ"), ValueLength: proto.Uint32(1),
			}},
		}
	}
	return proto.Marshal(out)
}

func testKeyRequest(id uint64) *api.ApplyRequest {
	return &api.ApplyRequest{
		ContextId: id,
		Input:     &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_Character{Character: "a"}}},
	}
}

func BenchmarkConversionPaths(b *testing.B) {
	// Both paths use the same gRPC transport and pre-encoded engine fixture.
	reply, err := fakeConversionReply(&wire.Input{Type: wire.Input_SEND_KEY.Enum(), Id: proto.Uint64(42)})
	if err != nil {
		b.Fatal(err)
	}
	conn := conversionTestClient(b, func(context.Context, []byte) ([]byte, error) { return reply, nil })
	ctx := context.Background()
	client := api.NewInputMethodClient(conn)
	input, err := client.Open(ctx, &emptypb.Empty{})
	if err != nil {
		b.Fatal(err)
	}
	old := &wire.Input{
		Type: wire.Input_SEND_KEY.Enum(), Id: proto.Uint64(42), Key: &wire.KeyEvent{KeyCode: proto.Uint32('a')},
	}
	b.Run("Mozc", func(b *testing.B) {
		for b.Loop() {
			input, err := proto.Marshal(old)
			if err != nil {
				b.Fatal(err)
			}
			var response wrapperspb.BytesValue
			if err := conn.Invoke(ctx, callMethod, wrapperspb.Bytes(input), &response); err != nil {
				b.Fatal(err)
			}
			var output wire.Output
			if err := proto.Unmarshal(response.Value, &output); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Common", func(b *testing.B) {
		request := testKeyRequest(input.Id)
		for b.Loop() {
			if _, err := client.Apply(ctx, request); err != nil {
				b.Fatal(err)
			}
		}
	})
}
