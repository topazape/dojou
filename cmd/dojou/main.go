//go:build darwin && arm64

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/topazape/dojou/internal/dictionary"
	"github.com/topazape/dojou/internal/proxy"
)

func main() {
	socketDir := fmt.Sprintf("/tmp/dojou-%d", os.Geteuid())
	if len(os.Args) >= 2 && os.Args[1] == "dict" {
		if err := runDictionary(os.Args[2:], filepath.Join(socketDir, "mozc.sock")); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: dojou serve | dojou dict <command>")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	state, profile, err := dictionaryPaths()
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		log.Fatal(err)
	}
	if err := proxy.Serve(ctx, socketDir, dictionary.Store(state), profile, cfg.Engines.Mozc.LiveConversion); err != nil {
		log.Fatal(err)
	}
}
