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

	"github.com/dojou-dev/dojou/internal/dictionary"
	"github.com/dojou-dev/dojou/internal/proxy"
	"google.golang.org/grpc"
)

func main() {
	socketDir := fmt.Sprintf("/tmp/dojou-%d", os.Geteuid())
	if len(os.Args) >= 2 && os.Args[1] == "engine" {
		if err := runEngine(os.Args[2:], filepath.Join(socketDir, proxy.SocketName)); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "dict" {
		if err := runDictionary(os.Args[2:], filepath.Join(socketDir, proxy.SocketName)); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: dojou serve | dojou dict <command> | dojou engine [command]")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	state, err := dictionaryPath()
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := readConfig(configPath(), true)
	if err != nil {
		log.Fatal(err)
	}
	err = proxy.Serve(ctx, socketDir, func(server grpc.ServiceRegistrar) (func(), error) {
		return cfg.register(ctx, server, dictionary.Store(state))
	})
	if err != nil {
		log.Fatal(err)
	}
}
