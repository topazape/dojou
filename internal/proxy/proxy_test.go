//go:build darwin && arm64

package proxy

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSocketPermissionsAndLock(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dojou-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	_, cleanup, err := listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "dojou.sock"): 0600} {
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
}

func TestListenRecoversStaleSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dojou-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "dojou.sock")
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
