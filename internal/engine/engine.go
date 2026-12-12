package engine

import (
	"context"
	"os"
	"strings"

	api "github.com/dojou-dev/dojou/api/enginev1"
	"google.golang.org/protobuf/types/known/emptypb"
)

type Service struct {
	api.UnimplementedEngineServer
	ConfigPath string
	Inspect    func(context.Context, bool) *api.Runtime
}

func (s *Service) Current(ctx context.Context, _ *emptypb.Empty) (*api.Runtime, error) {
	r := s.Inspect(ctx, true)
	r.ConfigPath = s.ConfigPath
	return r, nil
}

func (s *Service) Snapshot(ctx context.Context, _ *emptypb.Empty) (*api.Runtime, error) {
	r := s.Inspect(ctx, false)
	r.ConfigPath = s.ConfigPath
	return r, nil
}

type Field struct{ Label, Value string }
type Check struct{ Level, Message string }

type Report struct {
	Name, Executable, Version string
	Fields                    []Field
	Checks                    []Check
	Ready                     *bool
	Cached                    bool
}

func (r *Report) Field(label, value string) {
	r.Fields = append(r.Fields, Field{label, value})
}

func (r *Report) Check(level, message string) {
	r.Checks = append(r.Checks, Check{level, message})
}

func (c Check) Failed() bool { return c.Level == "FAIL" }

func (r *Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Failed() {
			return true
		}
	}
	return false
}

func (r *Report) Status() string {
	if r.Executable == "" && r.Ready == nil {
		return "not installed"
	}
	if r.Failed() {
		return "error"
	}
	if r.Ready != nil {
		if *r.Ready {
			return "ready"
		}
		return "error"
	}
	return "installed"
}

// Both Homebrew packages ship a build-info.txt alongside the executable.
func Version(path, key string) string {
	data, err := os.ReadFile(path)
	if err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, key+"="); ok {
				return value
			}
		}
	}
	return "-"
}
