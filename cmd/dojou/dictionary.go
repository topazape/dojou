//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/adrg/xdg"
	"github.com/topazape/dojou/internal/dictionary"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func runDictionary(args []string, state, profile, socket string) error {
	const usage = "usage: dojou dict add <name> <file.tsv> | add <name> --git <URL> --ref <ref> --path <TSV> | list | update <name> | remove <name> | sync"
	if len(args) == 0 {
		return errors.New(usage)
	}
	gitAdd := len(args) == 8 && args[0] == "add" && args[2] == "--git" && args[4] == "--ref" && args[6] == "--path"
	expected := map[string]int{"add": 3, "list": 1, "update": 2, "remove": 2, "sync": 1}
	if len(args) != expected[args[0]] && !gitAdd {
		return errors.New(usage)
	}

	store := dictionary.Store(state)
	unlock, err := store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	switch args[0] {
	case "add":
		if gitAdd {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			return store.AddGit(ctx, args[1], dictionary.GitSource{URL: args[3], Ref: args[5], Path: args[7]})
		}
		return store.Add(args[1], args[2])
	case "update":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return store.UpdateGit(ctx, args[1])
	case "remove":
		return store.Remove(args[1])
	case "list":
		packages, err := store.Packages()
		if err != nil {
			return err
		}
		for _, pkg := range packages {
			if pkg.Source == nil {
				fmt.Println(pkg.Name)
				continue
			}
			applied := pkg.Applied
			if applied == "" {
				applied = "-"
			}
			fmt.Printf("%s\tgit=%s\tref=%s\tpath=%s\tfetched=%s\tapplied=%s\n",
				pkg.Name, pkg.Source.URL, pkg.Source.Ref, pkg.Source.Path, pkg.Revision, applied)
		}
		return nil
	case "sync":
		return store.Sync(func(entries []dictionary.Entry) error {
			return dictionary.SyncMozc(profile, entries, func() error { return reloadMozc(socket) })
		})
	}
	return nil
}

func reloadMozc(socket string) error {
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// commands.Input.type = RELOAD_AND_WAIT (15).
	request := wrapperspb.Bytes(protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 15))
	response := new(wrapperspb.BytesValue)
	if err := conn.Invoke(ctx, "/dojou.mozc.v1.Mozc/Call", request, response); err != nil {
		return fmt.Errorf("reload Mozc dictionary: %w", err)
	}
	data := response.Value
	hasID := false
	for len(data) != 0 {
		tag, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return fmt.Errorf("decode Mozc reload response: %w", protowire.ParseError(n))
		}
		if kind == protowire.VarintType {
			switch tag {
			case 1: // commands.Output.id is set even for sessionless responses.
				hasID = true
			case 11: // commands.Output.error_code
				_, _, header := protowire.ConsumeTag(data[:n])
				if code, _ := protowire.ConsumeVarint(data[header:n]); code != 0 {
					return fmt.Errorf("Mozc rejected dictionary reload (code %d)", code)
				}
			}
		}
		data = data[n:]
	}
	if !hasID {
		return errors.New("invalid Mozc reload response: missing session ID")
	}
	return nil
}

func dictionaryPaths() (state, profile string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	support := filepath.Join(home, "Library", "Application Support")
	profile = filepath.Join(support, "Mozc")
	if override := os.Getenv("DOJOU_DICTIONARY_DIR"); override != "" {
		if !filepath.IsAbs(override) {
			return "", "", errors.New("DOJOU_DICTIONARY_DIR must be an absolute path")
		}
		return override, profile, nil
	}
	dataHome := xdg.DataHome
	if !filepath.IsAbs(dataHome) {
		dataHome = support
	}
	return filepath.Join(dataHome, "dojou", "dictionaries"), profile, nil
}
