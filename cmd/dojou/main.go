//go:build darwin && arm64

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/topazape/dojou/internal/proxy"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: dojou serve")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := proxy.Serve(ctx, fmt.Sprintf("/tmp/dojou-%d", os.Geteuid())); err != nil {
		log.Fatal(err)
	}
}
