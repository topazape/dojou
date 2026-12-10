//go:build darwin && cgo

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	callMethod = "/dojou.mozc.v1.Mozc/Call"
	maxPayload = 16 << 20
)

type proxy struct {
	call func(context.Context, []byte) ([]byte, error)
}

func newServer(call func(context.Context, []byte) ([]byte, error)) *grpc.Server {
	server := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxPayload+16),
		grpc.MaxSendMsgSize(maxPayload+16),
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
		if len(input) > maxPayload {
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

func serve(ctx context.Context, dir string) error {
	listener, cleanup, err := listen(dir)
	if err != nil {
		return err
	}
	defer cleanup()
	server := newServer(mozcCall)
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

func main() {
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: dojou serve")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := serve(ctx, fmt.Sprintf("/tmp/dojou-%d", os.Geteuid())); err != nil {
		log.Fatal(err)
	}
}
