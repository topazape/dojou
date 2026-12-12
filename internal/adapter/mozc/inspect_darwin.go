//go:build darwin && arm64

package mozc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	api "github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/internal/engine"
)

const prefix = "/opt/homebrew/opt/mozc-server-macos"

func Executable() string {
	path := filepath.Join(prefix, "MozcConverter.app/Contents/MacOS/MozcConverter")
	path, _ = exec.LookPath(path)
	return path
}

func responding(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, err := (&settingsServer{call: Call}).config(ctx)
	return err == nil
}

func (cfg Config) Current(ctx context.Context) *api.Runtime {
	ready := responding(ctx)
	return &api.Runtime{Name: "mozc", Ready: &ready, LiveConversion: &cfg.LiveConversion}
}

func Inspect(ctx context.Context, detail bool, active *api.Runtime, cfg Config) engine.Report {
	r := engine.Report{Name: "mozc", Executable: Executable(), Version: engine.Version(filepath.Join(prefix, "build-info.txt"), "mozc_version")}
	live := cfg.LiveConversion
	if active != nil {
		r.Ready = active.Ready
		live = active.GetLiveConversion()
	}
	if r.Executable == "" && active == nil {
		return r
	}
	if !detail {
		return r
	}
	r.Field("Live conversion", fmt.Sprint(live))
	target := fmt.Sprintf("gui/%d/org.mozc.inputmethod.Japanese.Converter", os.Getuid())
	err := exec.CommandContext(ctx, "/bin/launchctl", "print", target).Run()
	if err == nil {
		r.Field("LaunchAgent", "registered")
		r.Check("PASS", "LaunchAgent registered.")
	} else {
		r.Field("LaunchAgent", "not detected")
		r.Check("WARN", "Check LaunchAgent registration with: brew services info mozc-server-macos")
	}
	if active == nil {
		ready := responding(ctx)
		r.Ready = &ready
	}
	if r.Ready != nil && *r.Ready {
		r.Field("Mach IPC", "responding")
		r.Check("PASS", "Mozc responded over Mach IPC.")
	} else {
		r.Field("Mach IPC", "unavailable")
		r.Check("FAIL", "Mozc did not respond. Check setup and run: brew services start mozc-server-macos")
	}
	return r
}
