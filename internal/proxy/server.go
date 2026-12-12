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

	"google.golang.org/grpc"
)

const SocketName = "dojou.sock"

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
	path := filepath.Join(dir, SocketName)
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

// Serve runs the registered services on the per-user socket until ctx is canceled.
func Serve(ctx context.Context, dir string, register func(grpc.ServiceRegistrar) (func(), error)) error {
	// Disable BDP probes to stay within the Swift HTTP/2 control-frame rate limit.
	server := grpc.NewServer(grpc.WaitForHandlers(true), grpc.StaticConnWindowSize(65535),
		grpc.MaxRecvMsgSize((16<<20)+16), grpc.MaxSendMsgSize((16<<20)+16))
	listener, cleanup, err := listen(dir)
	if err != nil {
		return err
	}
	defer cleanup()
	shutdown, err := register(server)
	if err != nil {
		return err
	}
	if shutdown != nil {
		defer shutdown()
	}
	defer server.Stop()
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
