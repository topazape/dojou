package karukan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/BurntSushi/toml"
	api "github.com/dojou-dev/dojou/api/enginev1"
	management "github.com/dojou-dev/dojou/internal/engine"
)

// Never queue a diagnostic probe behind input, or bind the child lifetime
// to the diagnostic client's connection.
func (e *engine) current(ctx context.Context, probeServer bool) *api.Runtime {
	r := &api.Runtime{Name: "karukan", Executable: e.binary}
	if ctx.Err() != nil || !e.mu.TryLock() {
		return r
	}
	defer e.mu.Unlock()
	ready := false
	r.Ready = &ready
	if e.child == nil {
		return r
	}
	r.Pid = uint32(e.child.cmd.Process.Pid)
	r.Version = e.version
	// Karukan serializes all requests. A diagnostic on the input stream
	// would delay the next keystroke even after the diagnostic timed out.
	if !probeServer || e.active {
		r.Model = e.model
		r.Cached = true
		ready = !e.lastFailed
		return r
	}
	var result struct {
		Initialized bool
		Model       string `json:"model_name"`
	}
	probe, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := e.child.call(probe, "status", struct{}{}, &result); err != nil {
		if probe.Err() != nil {
			r.Ready = nil
		} else {
			e.lastFailed = true
		}
		return r
	}
	e.lastFailed = !result.Initialized
	e.model = result.Model
	r.Model = result.Model
	ready = result.Initialized
	return r
}

func Inspect(active *api.Runtime) management.Report {
	binary, _ := Executable()
	r := management.Report{Name: "karukan", Executable: binary, Version: "-"}
	if active != nil {
		r.Executable = active.Executable
		r.Ready = active.Ready
		r.Cached = active.Cached
		if active.Pid != 0 {
			r.Field("PID", strconv.Itoa(int(active.Pid)))
		}
		if active.Model != "" {
			label := "Reported model"
			if active.Cached {
				label = "Last reported model"
			}
			r.Field(label, active.Model)
		}
		if active.Version != "" {
			r.Version = active.Version
		}
	}
	if r.Executable != "" && r.Version == "-" {
		if resolved, err := filepath.EvalSymlinks(r.Executable); err == nil {
			r.Version = management.Version(filepath.Join(filepath.Dir(resolved), "../share/karukan-server-macos/build-info.txt"), "binary_version")
		}
	}
	if r.Executable == "" {
		return r
	}
	if active == nil {
		r.Check("SKIP", "Karukan is inactive. Server response unverified.")
	} else if active.Ready == nil {
		r.Check("SKIP", "Karukan is busy. Try again when input is idle.")
	} else if !active.GetReady() {
		r.Check("FAIL", "Karukan did not respond. Check the server and restart dojou.")
	} else {
		if active.Cached {
			r.Check("SKIP", "Input context open. Showing last reported state.")
		} else {
			r.Check("PASS", "Karukan responded to status.")
		}
		if active.Model == "loading" {
			r.Check("WARN", "Model is loading. Check again later.")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		r.Check("FAIL", "Cannot locate the Karukan profile.")
		return r
	}
	dir := filepath.Join(home, "Library/Application Support/com.karukan.karukan-im")
	path := filepath.Join(dir, "config.toml")
	r.Field("Config", path)
	var cfg struct {
		Conversion struct {
			Live       bool `toml:"live_conversion"`
			Model      string
			Dictionary string `toml:"dict_path"`
		}
		Models map[string]any
	}
	cfg.Conversion.Live = true
	cfg.Conversion.Model = "jinen-v2-small-q8"
	cfg.Conversion.Dictionary = filepath.Join(dir, "dict.bin")
	if _, err := toml.DecodeFile(path, &cfg); errors.Is(err, os.ErrNotExist) {
		r.Check("PASS", "Using Karukan defaults.")
	} else if err != nil {
		r.Check("FAIL", "Check Karukan configuration: "+path)
		return r
	} else {
		r.Check("PASS", "Karukan configuration parsed.")
	}
	r.Field("Live conversion (config)", strconv.FormatBool(cfg.Conversion.Live))
	model := cfg.Conversion.Model
	r.Field("Configured model", model)
	if local, ok := cfg.Models[model].(string); ok {
		if !regular(local) {
			r.Check("FAIL", "Local model missing or empty: "+local+"\n      Check [models] in "+path)
		} else {
			r.Check("PASS", "Local model found: "+local)
		}
	} else if active == nil || active.Model == "" {
		r.Check("SKIP", "Model availability unverified. To download models: karukan-imserver --prefetch-models")
	}
	dict := cfg.Conversion.Dictionary
	if regular(dict) {
		r.Field("Dictionary", dict)
		r.Check("PASS", "System dictionary found: "+dict)
	} else {
		r.Field("Dictionary", dict+" (not found)")
		r.Check("WARN", "Check the system dictionary at "+dict+"\n      See https://github.com/dojou-dev/karukan-server-macos")
	}
	return r
}

func regular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
