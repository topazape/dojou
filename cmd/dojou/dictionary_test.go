//go:build darwin && arm64

package main

import (
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
)

func TestDictionaryPaths(t *testing.T) {
	home := t.TempDir()
	support := filepath.Join(home, "Library", "Application Support")
	data := filepath.Join(home, ".local", "share")
	custom := filepath.Join(home, "custom-dictionaries")
	for _, tc := range []struct {
		name, dataHome, override, want string
		wantError                      bool
	}{
		{name: "macOS default", want: filepath.Join(support, "dojou", "dictionaries")},
		{name: "XDG data home", dataHome: data, want: filepath.Join(data, "dojou", "dictionaries")},
		{name: "invalid XDG data home", dataHome: "relative", want: filepath.Join(support, "dojou", "dictionaries")},
		{name: "explicit override", dataHome: data, override: custom, want: custom},
		{name: "invalid override", dataHome: data, override: "relative", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(xdg.Reload)
			t.Setenv("HOME", home)
			t.Setenv("XDG_DATA_HOME", tc.dataHome)
			t.Setenv("DOJOU_DICTIONARY_DIR", tc.override)
			xdg.Reload()

			state, profile, err := dictionaryPaths()
			if tc.wantError {
				if err == nil {
					t.Fatal("expected the relative override to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if state != tc.want || profile != filepath.Join(support, "Mozc") {
				t.Fatalf("unexpected dictionary paths: store=%q, Mozc=%q", state, profile)
			}
		})
	}
}
