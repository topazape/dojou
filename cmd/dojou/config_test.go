//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"
	"google.golang.org/grpc"
)

func TestConfigPath(t *testing.T) {
	home := t.TempDir()
	support := filepath.Join(home, "Library", "Application Support")
	custom := filepath.Join(home, "config")
	for _, tc := range []struct{ name, env, base string }{
		{"macOS default", "", support},
		{"relative XDG path", "relative", support},
		{"absolute XDG path", custom, custom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(xdg.Reload)
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", tc.env)
			xdg.Reload()
			if got, want := configPath(), filepath.Join(tc.base, "dojou", "config.toml"); got != want {
				t.Fatalf("configPath() = %q, want %q", got, want)
			}
		})
	}
}

func TestConfigFirstStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dojou", "config.toml")
	cfg, err := readConfig(path, true)
	if err != nil || cfg.Engine != "mozc" || cfg.Engines.Mozc.LiveConversion {
		t.Fatalf("first start: %+v, %v", cfg, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != defaultConfig {
		t.Fatalf("generated config = %q, %v", data, err)
	}
}

func TestExistingConfig(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		live          bool
		wantError     string
	}{
		{"partial", "# my settings\n[engines.mozc]\nlive_conversion = true\n", true, ""},
		{"omitted", "engine = 'mozc'\n", false, ""},
		{"syntax", "engine = [\n", false, "toml"},
		{"type", "engines.mozc.live_conversion = 1", false, "bool"},
		{"unknown", "engines.mocz.live_conversion = true", false, "mocz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := readConfig(path, true)
			if tc.wantError == "" {
				if err != nil || cfg.Engine != "mozc" || cfg.Engines.Mozc.LiveConversion != tc.live {
					t.Fatalf("config = %+v, %v", cfg, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("unexpected error: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tc.content {
				t.Fatalf("existing file changed: %q, %v", data, err)
			}
		})
	}
}

func TestConfiguredServices(t *testing.T) {
	cfg, err := readConfig(filepath.Join(t.TempDir(), "config.toml"), true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	defer server.Stop()
	if _, err := cfg.register(t.Context(), server, ""); err != nil {
		t.Fatal(err)
	}
	services := server.GetServiceInfo()
	for _, name := range []string{"dojou.engine.v1.Engine", "dojou.ime.v1.InputMethod", "dojou.dictionary.v1.Dictionary", "dojou.settings.v1.EngineSettings"} {
		if _, ok := services[name]; !ok {
			t.Fatalf("missing service %s", name)
		}
	}
	if len(services) != 4 {
		t.Fatalf("unexpected services: %v", services)
	}
	cfg.Engine = "unknown"
	if _, err := cfg.register(t.Context(), server, ""); err == nil || !strings.Contains(err.Error(), cfg.Engine) {
		t.Fatalf("unknown engine: %v", err)
	}
}
