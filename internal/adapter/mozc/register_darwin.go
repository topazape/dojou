//go:build darwin && arm64

package mozc

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/api/settingsv1"
	"github.com/dojou-dev/dojou/internal/conversion"
	"github.com/dojou-dev/dojou/internal/dictionary"
	"github.com/dojou-dev/dojou/internal/dictionaryrpc"
	"github.com/dojou-dev/dojou/internal/engine"
	"google.golang.org/grpc"
)

type Config struct {
	LiveConversion bool `toml:"live_conversion"`
}

func (cfg Config) Register(ctx context.Context, server grpc.ServiceRegistrar, store dictionary.Store, configPath string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	profile := filepath.Join(home, "Library", "Application Support", "Mozc")
	var lastResponse atomic.Pointer[bool]
	available, unavailable := true, false
	call := func(ctx context.Context, input []byte) ([]byte, error) {
		data, err := Call(ctx, input)
		if err == nil {
			lastResponse.Store(&available)
		} else if ctx.Err() == nil {
			lastResponse.Store(&unavailable)
		}
		return data, err
	}
	enginev1.RegisterEngineServer(server, &engine.Service{ConfigPath: configPath, Inspect: func(ctx context.Context, probe bool) *enginev1.Runtime {
		if probe {
			ready := responding(ctx)
			lastResponse.Store(&ready)
		}
		return &enginev1.Runtime{Name: "mozc", Ready: lastResponse.Load(), LiveConversion: &cfg.LiveConversion, Cached: !probe}
	}})
	imev1.RegisterInputMethodServer(server, conversion.NewServer(ConversionEngine{Call: call, LiveConversion: cfg.LiveConversion}))
	settingsv1.RegisterEngineSettingsServer(server, &settingsServer{call: call})
	dictionaryrpc.Register(ctx, server, store, profile, ValidateDictionary, func(ctx context.Context, entries []dictionary.Entry) error {
		return SyncDictionary(ctx, profile, entries, call)
	})
	return nil
}
