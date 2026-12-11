//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/adrg/xdg"
)

type config struct {
	Engine  string `toml:"engine"`
	Engines struct {
		Mozc struct {
			LiveConversion bool `toml:"live_conversion"`
		} `toml:"mozc"`
	} `toml:"engines"`
}

const defaultConfig = `engine = "mozc"

[engines.mozc]
live_conversion = false
`

func configPath() string {
	return filepath.Join(xdg.ConfigHome, "dojou", "config.toml")
}

func loadConfig(path string) (config, error) {
	var cfg config
	if _, err := toml.Decode(defaultConfig, &cfg); err != nil {
		return cfg, fmt.Errorf("invalid built-in configuration: %w", err)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		err = createDefaultConfig(path)
		if err == nil {
			return cfg, nil
		}
		if errors.Is(err, os.ErrExist) {
			data, err = os.ReadFile(path)
		}
	}
	if err != nil {
		return cfg, fmt.Errorf("load %s: %w", path, err)
	}
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Engine != "mozc" {
		return cfg, fmt.Errorf("%s: unsupported engine %q", path, cfg.Engine)
	}
	if keys := meta.Undecoded(); len(keys) != 0 {
		return cfg, fmt.Errorf("%s: unknown setting %q", path, keys[0])
	}
	return cfg, nil
}

func createDefaultConfig(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(defaultConfig); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish the complete file without replacing one created concurrently.
	return os.Link(file.Name(), path)
}
