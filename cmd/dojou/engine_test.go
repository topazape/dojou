//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adrg/xdg"
	"github.com/dojou-dev/dojou/internal/engine"
)

func TestEngineSelection(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"# example\n[engines.mozc]\nlive_conversion=true\n", "engine = \"karukan\"\n# example\n[engines.mozc]\nlive_conversion=true\n"},
		{"  'engine' = 'mozc' # keep\r\n", "  'engine' = \"karukan\" # keep\r\n"},
		{"engine = \"mozc\"", "engine = \"karukan\""},
		{"engine = \"karukan\" # unchanged", "engine = \"karukan\" # unchanged"},
	} {
		edited, err := editSelection("config.toml", []byte(tc.input), "karukan")
		if err != nil || string(edited) != tc.want {
			t.Errorf("edit %q: %q, %v", tc.input, edited, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if cfg, err := readConfig(path, false); err != nil || cfg.Engine != "mozc" {
		t.Fatal(cfg, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("inspection created a config file")
	}
	if err := selectEngine(path, "karukan"); err != nil {
		t.Fatal(err)
	}
	if cfg, err := readConfig(path, false); err != nil || cfg.Engine != "karukan" {
		t.Fatal(cfg, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"mozc", "karukan", "mozc"} {
		wg.Go(func() {
			if err := selectEngine(link, name); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(path, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("engine = ["), 0600); err != nil {
		t.Fatal(err)
	}
	if err := selectEngine(path, "mozc"); err == nil {
		t.Fatal("accepted invalid config")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "engine = [" {
		t.Fatal("invalid config overwritten")
	}
}

func TestEngineCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Cleanup(xdg.Reload)
	xdg.Reload()
	socket := filepath.Join(home, "absent.sock")
	run := func(args ...string) (string, error) {
		t.Helper()
		file, err := os.CreateTemp(home, "output")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		original := os.Stdout
		os.Stdout = file
		defer func() { os.Stdout = original }()
		err = runEngine(args, socket)
		data, readErr := os.ReadFile(file.Name())
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(data), err
	}
	if out, err := run(); err != nil || !strings.Contains(out, "dojou is stopped.") || !strings.Contains(out, "Next start: mozc") {
		t.Fatalf("offline list: %s %v", out, err)
	}
	if _, err := run("use", "unknown"); err == nil {
		t.Fatal("accepted unsupported engine")
	}
	if _, err := os.Stat(configPath()); !os.IsNotExist(err) {
		t.Fatal("unexpected config write")
	}
	binary := filepath.Join(home, "karukan-imserver")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	profile := filepath.Join(home, "Library/Application Support/com.karukan.karukan-im")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "config.toml"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("use", "karukan"); err != nil || !strings.Contains(out, "brew services start dojou") {
		t.Fatalf("use: %s %v", out, err)
	}
	if out, err := run("doctor"); err == nil || !strings.Contains(out, "FAIL") {
		t.Fatalf("doctor: %s %v", out, err)
	}
}

func TestEngineReport(t *testing.T) {
	r := engine.Report{Name: "karukan"}
	if r.Status() != "not installed" || doctor(r, "", "install", nil, nil) == nil {
		t.Fatal("missing executable")
	}
	r.Executable = "karukan-imserver"
	r.Check("WARN", "dictionary missing")
	if r.Status() != "installed" || doctor(r, "", "install", nil, nil) != nil {
		t.Fatal("warning blocked use")
	}
	r.Check("FAIL", "missing model")
	if r.Status() != "error" || doctor(r, "", "install", nil, nil) == nil {
		t.Fatal("diagnosis missed error")
	}
}
