//go:build darwin && arm64

package mozc

import (
	"context"
	"os"
	"path/filepath"

	"github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/api/settingsv1"
	"github.com/dojou-dev/dojou/internal/conversion"
	"github.com/dojou-dev/dojou/internal/dictionary"
	"github.com/dojou-dev/dojou/internal/dictionaryrpc"
	"google.golang.org/grpc"
)

type Config struct {
	LiveConversion bool `toml:"live_conversion"`
}

func (cfg Config) Register(ctx context.Context, server grpc.ServiceRegistrar, store dictionary.Store) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	profile := filepath.Join(home, "Library", "Application Support", "Mozc")
	imev1.RegisterInputMethodServer(server, conversion.NewServer(ConversionEngine{Call: Call, LiveConversion: cfg.LiveConversion}))
	settingsv1.RegisterEngineSettingsServer(server, &settingsServer{call: Call})
	dictionaryrpc.Register(ctx, server, store, profile, ValidateDictionary, func(ctx context.Context, entries []dictionary.Entry) error {
		return SyncDictionary(ctx, profile, entries, Call)
	})
	return nil
}
