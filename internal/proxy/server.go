//go:build darwin && arm64

package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	api "github.com/topazape/dojou/api/imev1"
	"github.com/topazape/dojou/internal/adapter/mozc"
	"github.com/topazape/dojou/internal/conversion"
	"github.com/topazape/dojou/internal/dictionary"
	"github.com/topazape/dojou/internal/dictionaryrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	callMethod = "/dojou.mozc.v1.Mozc/Call"
)

type proxy struct {
	call func(context.Context, []byte) ([]byte, error)
}

func newServer(call func(context.Context, []byte) ([]byte, error)) *grpc.Server {
	server := grpc.NewServer(
		// BDP probes can exceed the Swift client's HTTP/2 control frame rate limit
		// during continuous input. Keep the default window size and disable probing.
		grpc.StaticConnWindowSize(65535),
		grpc.MaxRecvMsgSize(mozc.MaxPayload+16),
		grpc.MaxSendMsgSize(mozc.MaxPayload+16),
	)
	// BytesValue already has generated Go bindings. Register the single RPC directly.
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: "dojou.mozc.v1.Mozc",
		HandlerType: (*interface{})(nil),
		Metadata:    "api/mozc.proto",
		Methods:     []grpc.MethodDesc{{MethodName: "Call", Handler: handleCall}},
	}, proxy{call: call})
	return server
}

func handleCall(service any, ctx context.Context, decode func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	request := new(wrapperspb.BytesValue)
	if err := decode(request); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request envelope")
	}
	call := func(ctx context.Context, message any) (any, error) {
		input := message.(*wrapperspb.BytesValue).Value
		if len(input) == 0 {
			return nil, status.Error(codes.InvalidArgument, "empty Mozc input")
		}
		if len(input) > mozc.MaxPayload {
			return nil, status.Error(codes.ResourceExhausted, "Mozc input exceeds size limit")
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		output, err := service.(proxy).call(ctx, input)
		if err != nil {
			return nil, err
		}
		return wrapperspb.Bytes(output), nil
	}
	if interceptor == nil {
		return call(ctx, request)
	}
	return interceptor(ctx, request, &grpc.UnaryServerInfo{Server: service, FullMethod: callMethod}, call)
}

func listen(dir string) (*net.UnixListener, func(), error) {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, nil, errors.New("socket directory must be owned by the current user with mode 0700")
	}

	// Keep the lock file in place so competing starts always lock the same inode.
	fd, err := syscall.Open(filepath.Join(dir, "serve.lock"), syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, nil, err
	}
	release := func() { _ = syscall.Close(fd) }
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		release()
		return nil, nil, fmt.Errorf("lock socket directory: %w", err)
	}
	path := filepath.Join(dir, "mozc.sock")
	info, err = os.Lstat(path)
	switch {
	case err == nil && info.Mode()&os.ModeSocket != 0:
		err = os.Remove(path)
	case err == nil:
		err = errors.New("socket path is occupied by a non-socket file")
	case errors.Is(err, os.ErrNotExist):
		err = nil
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		release()
		return nil, nil, err
	}
	cleanup := func() {
		_ = listener.Close()
		release()
	}
	if err := os.Chmod(path, 0600); err != nil {
		cleanup()
		return nil, nil, err
	}
	return listener, cleanup, nil
}

func registerConversion(server *grpc.Server, call func(context.Context, []byte) ([]byte, error), settings *conversion.Settings) {
	api.RegisterInputMethodServer(server, conversion.NewServer(mozc.ConversionEngine{Call: call}, settings))
	api.RegisterConversionSettingsServer(server, settings)
}

// Serve runs the local conversion and management services until ctx is canceled.
func Serve(ctx context.Context, dir string, store dictionary.Store, profile string) error {
	listener, cleanup, err := listen(dir)
	if err != nil {
		return err
	}
	defer cleanup()
	settings, err := conversion.LoadSettings(filepath.Join(filepath.Dir(string(store)), "live-conversion"))
	if err != nil {
		return fmt.Errorf("load conversion settings: %w", err)
	}
	server := newServer(mozc.Call)
	registerConversion(server, mozc.Call, settings)
	dictionaryrpc.Register(ctx, server, store, profile, mozc.ValidateDictionary,
		func(ctx context.Context, entries []dictionary.Entry) error {
			return mozc.SyncDictionary(ctx, profile, entries, mozc.Call)
		})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			server.GracefulStop()
		case <-stop:
		}
	}()
	return server.Serve(listener)
}
