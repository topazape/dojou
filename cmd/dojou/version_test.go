//go:build darwin && arm64

package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionString(t *testing.T) {
	info := &debug.BuildInfo{Settings: []debug.BuildSetting{
		{Key: "vcs", Value: "git"},
		{Key: "vcs.revision", Value: "abcdef123456"},
	}}
	for _, tc := range []struct {
		tag  string
		info *debug.BuildInfo
		want string
	}{
		{"dev", nil, "dev"},
		{"dev", &debug.BuildInfo{}, "dev"},
		{"dev", info, "dev (abcdef1)"},
		{"v1.2.3", info, "v1.2.3"},
	} {
		if got := versionString(tc.tag, tc.info); got != tc.want {
			t.Errorf("versionString(%q, %v) = %q, want %q", tc.tag, tc.info, got, tc.want)
		}
	}
}
