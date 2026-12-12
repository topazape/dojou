//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	api "github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/internal/adapter/karukan"
	"github.com/dojou-dev/dojou/internal/adapter/mozc"
	"github.com/dojou-dev/dojou/internal/engine"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

const engineUsage = `usage: dojou engine [list | info [engine] | doctor [engine] | use <engine>]
Supported engines: mozc, karukan`

func currentEngine(socket string) (*api.Runtime, error) {
	if _, err := os.Stat(socket); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return api.NewEngineClient(conn).Current(ctx, &emptypb.Empty{})
}

func inspectEngine(name string, detail bool, current *api.Runtime, cfg config) engine.Report {
	if current.GetName() != name {
		current = nil
	}
	if name == "karukan" {
		return karukan.Inspect(current)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return mozc.Inspect(ctx, detail, current, cfg.Engines.Mozc)
}

func runEngine(args []string, socket string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	command := args[0]
	switch command {
	case "-h", "--help", "help":
		fmt.Println(engineUsage)
		return nil
	case "list":
		if len(args) != 1 {
			return errors.New(engineUsage)
		}
	case "info", "doctor":
		if len(args) > 2 {
			return errors.New(engineUsage)
		}
	case "use":
		if len(args) != 2 {
			return errors.New(engineUsage)
		}
	default:
		return errors.New(engineUsage)
	}
	current, rpcErr := currentEngine(socket)
	path := configPath()
	if current.GetConfigPath() != "" {
		path = current.ConfigPath
	}
	if rpcErr != nil {
		fmt.Fprintln(os.Stderr, "Cannot query dojou. Current engine unknown. Check the service and daemon version.")
	}
	cfg, cfgErr := readSelection(path)
	if cfgErr == nil && cfg.Engine != "mozc" && cfg.Engine != "karukan" {
		cfgErr = fmt.Errorf("unsupported engine %q in %s", cfg.Engine, path)
	}
	if cfgErr != nil && command != "use" {
		fmt.Fprintln(os.Stderr, "Configuration error:", cfgErr)
	}
	if command == "list" {
		printEngines(current, cfg, cfgErr, rpcErr)
		return nil
	}
	name := current.GetName()
	if len(args) == 2 {
		name = args[1]
	} else if name == "" {
		if cfgErr != nil {
			return errors.New("specify an engine or fix the configuration")
		}
		name = cfg.Engine
		fmt.Println("Using startup selection:", name)
	}
	if name != "mozc" && name != "karukan" {
		return fmt.Errorf("unknown engine %q (choose mozc or karukan)", name)
	}
	install := "brew install dojou-dev/tap/" + name + "-server-macos"
	if command == "use" {
		if inspectEngine(name, false, nil, cfg).Executable == "" {
			return fmt.Errorf("%s is not installed. Run: %s", name, install)
		}
		if err := selectEngine(path, name); err != nil {
			return err
		}
		fmt.Printf("Selected %s in %s.\n", name, path)
		if name != current.GetName() {
			action := "restart"
			if current == nil && rpcErr == nil {
				action = "start"
			}
			fmt.Printf("To apply, run: brew services %s dojou\n", action)
		}
		return nil
	}
	r := inspectEngine(name, true, current, cfg)
	if command == "info" {
		printEngineInfo(r, current, cfg, cfgErr, rpcErr, install)
		return nil
	}
	return doctor(r, path, install, cfgErr, rpcErr)
}

func printEngines(current *api.Runtime, cfg config, cfgErr, rpcErr error) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "  ENGINE\tVERSION\tSTATUS")
	for _, name := range []string{"mozc", "karukan"} {
		r := inspectEngine(name, false, current, cfg)
		marker := "  "
		if current.GetName() == name {
			marker = "* "
		}
		fmt.Fprintf(w, "%s%s\t%s\t%s\n", marker, name, r.Version, r.Status())
	}
	w.Flush()
	if current != nil {
		fmt.Println("\n* Current engine")
	} else if rpcErr == nil {
		fmt.Println("\ndojou is stopped.")
	}
	if cfgErr == nil && cfg.Engine != current.GetName() {
		fmt.Println("Next start:", cfg.Engine)
	}
}

func printEngineInfo(r engine.Report, current *api.Runtime, cfg config, cfgErr, rpcErr error, install string) {
	name := r.Name
	fmt.Printf("%s %s\n\n", name, r.Version)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "  Status\t"+r.Status())
	if rpcErr == nil {
		fmt.Fprintf(w, "  In use\t%t\n", current.GetName() == name)
	}
	if cfgErr == nil {
		fmt.Fprintf(w, "  Next start\t%t\n", cfg.Engine == name)
	}
	if r.Executable != "" {
		fmt.Fprintln(w, "  Executable\t"+r.Executable)
	}
	for _, field := range r.Fields {
		fmt.Fprintf(w, "  %s\t%s\n", field.Label, field.Value)
	}
	w.Flush()
	for _, check := range r.Checks {
		if check.Level == "FAIL" {
			fmt.Println("FAIL ", check.Message)
		}
	}
	if r.Executable == "" {
		fmt.Println("\nInstall with:", install)
	}
}

func doctor(r engine.Report, path, install string, cfgErr, rpcErr error) error {
	name := r.Name
	fmt.Printf("Checking %s...\n\n", name)
	if cfgErr != nil {
		r.Check("FAIL", "Fix dojou configuration: "+path)
	}
	if rpcErr != nil {
		r.Check("WARN", "Check dojou with: brew services info dojou")
	}
	if r.Executable == "" {
		r.Check("FAIL", "Executable missing. Run: "+install)
	} else {
		fmt.Println("PASS  Found", r.Executable)
	}
	failed := false
	for _, c := range r.Checks {
		fmt.Printf("%-5s %s\n", c.Level, c.Message)
		if c.Level == "FAIL" {
			failed = true
		}
	}
	if failed {
		return fmt.Errorf("%s checks failed", name)
	}
	if r.Ready == nil {
		fmt.Println("\nRuntime readiness unverified.")
	} else {
		fmt.Printf("\n%s is ready for input.\n", name)
	}
	return nil
}
