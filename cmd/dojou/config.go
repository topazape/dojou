//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/adrg/xdg"
	"github.com/dojou-dev/dojou/internal/adapter/karukan"
	"github.com/dojou-dev/dojou/internal/adapter/mozc"
	"github.com/dojou-dev/dojou/internal/dictionary"
	"google.golang.org/grpc"
)

type config struct {
	Engine  string `toml:"engine"`
	Engines struct {
		Mozc mozc.Config `toml:"mozc"`
	} `toml:"engines"`
}

const defaultEngine = "mozc"
const defaultConfig = `engine = "` + defaultEngine + `"

[engines.mozc]
live_conversion = false
`

func configPath() string {
	return filepath.Join(xdg.ConfigHome, "dojou", "config.toml")
}

func readConfig(path string, create bool) (config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(defaultConfig)
		if !create {
			return parseConfig(path, data)
		}
		err = publishConfig(path, data)
		if errors.Is(err, os.ErrExist) {
			data, err = os.ReadFile(path)
		}
	}
	if err != nil {
		return config{}, fmt.Errorf("load %s: %w", path, err)
	}
	return parseConfig(path, data)
}

func parseConfig(path string, data []byte) (config, error) {
	cfg := config{Engine: defaultEngine}
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if keys := meta.Undecoded(); len(keys) != 0 {
		return cfg, fmt.Errorf("%s: unknown setting %q", path, keys[0])
	}
	return cfg, nil
}

func publishConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish the complete file without replacing one created concurrently.
	return os.Link(file.Name(), path)
}

func (cfg config) register(ctx context.Context, server grpc.ServiceRegistrar, store dictionary.Store) (func(), error) {
	switch cfg.Engine {
	case "mozc":
		return nil, cfg.Engines.Mozc.Register(ctx, server, store, configPath())
	case "karukan":
		return karukan.Register(ctx, server, configPath())
	default:
		return nil, fmt.Errorf("unsupported engine %q", cfg.Engine)
	}
}
