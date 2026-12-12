//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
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
	if cfg, err := readSelection(path); err != nil || cfg.Engine != "mozc" {
		t.Fatal(cfg, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("inspection created a config file")
	}
	if err := selectEngine(path, "karukan"); err != nil {
		t.Fatal(err)
	}
	if cfg, err := readSelection(path); err != nil || cfg.Engine != "karukan" {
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
	if _, err := readSelection(path); err != nil {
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
