//go:build darwin && arm64

package mozc

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	api "github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/internal/adapter/mozc/wire"
	"github.com/dojou-dev/dojou/internal/conversion"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func conversionTestClient(tb testing.TB, liveConversion bool, call func(context.Context, []byte) ([]byte, error)) *grpc.ClientConn {
	tb.Helper()
	server := grpc.NewServer()
	api.RegisterInputMethodServer(server, conversion.NewServer(ConversionEngine{Call: call, LiveConversion: liveConversion}))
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
	conn := conversionTestClient(t, false, func(_ context.Context, data []byte) ([]byte, error) {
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

func TestLiveConversionFromServerConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
	}{{"off", false}, {"on", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var preview atomic.Bool
			conn := conversionTestClient(t, tc.enabled, func(_ context.Context, data []byte) ([]byte, error) {
				var input wire.Input
				if err := proto.Unmarshal(data, &input); err != nil {
					return nil, err
				}
				if input.GetKey().GetSpecialKey() == wire.KeyEvent_SPACE {
					preview.Store(true)
				}
				return fakeConversionReply(&input)
			})
			client := api.NewInputMethodClient(conn)
			session, err := client.Open(t.Context(), &emptypb.Empty{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Apply(t.Context(), testKeyRequest(session.Id)); err != nil {
				t.Fatal(err)
			}
			if preview.Load() != tc.enabled {
				t.Fatalf("preview = %t, want %t", preview.Load(), tc.enabled)
			}
		})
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

func BenchmarkCommonConversion(b *testing.B) {
	// Use a pre-encoded engine reply to measure the common conversion path.
	reply, err := fakeConversionReply(&wire.Input{Type: wire.Input_SEND_KEY.Enum(), Id: proto.Uint64(42)})
	if err != nil {
		b.Fatal(err)
	}
	conn := conversionTestClient(b, false, func(context.Context, []byte) ([]byte, error) { return reply, nil })
	ctx := context.Background()
	client := api.NewInputMethodClient(conn)
	input, err := client.Open(ctx, &emptypb.Empty{})
	if err != nil {
		b.Fatal(err)
	}
	request := testKeyRequest(input.Id)
	for b.Loop() {
		if _, err := client.Apply(ctx, request); err != nil {
			b.Fatal(err)
		}
	}
}
