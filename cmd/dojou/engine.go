//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/internal/adapter/karukan"
	"github.com/dojou-dev/dojou/internal/adapter/mozc"
	"github.com/dojou-dev/dojou/internal/engine"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

var supportedEngines = []string{"mozc", "karukan"}
var engineUsage = "usage: dojou engine [list | info [engine] | doctor [engine] | use <engine>]\nSupported engines: " + strings.Join(supportedEngines, ", ")

func currentEngine(socket string, probe bool) (*api.Runtime, error) {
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
	client := api.NewEngineClient(conn)
	if !probe {
		r, err := client.Snapshot(ctx, &emptypb.Empty{})
		if status.Code(err) != codes.Unimplemented {
			return r, err
		}
	}
	return client.Current(ctx, &emptypb.Empty{})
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
	var valid bool
	switch command {
	case "help", "--help", "-h":
		fmt.Println(engineUsage)
		return nil
	case "list":
		valid = len(args) == 1
	case "info", "doctor":
		valid = len(args) <= 2
	case "use":
		valid = len(args) == 2
	}
	if !valid {
		return errors.New(engineUsage)
	}
	if len(args) == 2 && !slices.Contains(supportedEngines, args[1]) {
		return fmt.Errorf("unknown engine %q (choose %s)", args[1], strings.Join(supportedEngines, " or "))
	}
	current, rpcErr := currentEngine(socket, command == "doctor" || command == "info")
	path := configPath()
	if current.GetConfigPath() != "" {
		path = current.ConfigPath
	}
	if rpcErr != nil {
		fmt.Fprintln(os.Stderr, "Cannot query dojou. Current engine unknown. Check the service and daemon version.")
	}
	if command == "use" {
		return useEngine(path, args[1], current, rpcErr)
	}
	cfg, cfgErr := readConfig(path, false)
	if cfgErr == nil && !slices.Contains(supportedEngines, cfg.Engine) {
		cfgErr = fmt.Errorf("unsupported engine %q in %s", cfg.Engine, path)
	}
	if cfgErr != nil {
		fmt.Fprintln(os.Stderr, "Configuration error:", cfgErr)
	}
	if command == "list" {
		printEngines(current, cfg, cfgErr, rpcErr)
		return nil
	}
	name := current.GetName()
	if len(args) == 2 {
		name = args[1]
	} else if name != "" && !slices.Contains(supportedEngines, name) {
		return fmt.Errorf("unsupported daemon engine %q", name)
	}
	if name == "" {
		if cfgErr != nil {
			return errors.New("specify an engine or fix the configuration")
		}
		name = cfg.Engine
		fmt.Println("Using startup selection:", name)
	}
	install := installCommand(name)
	r := inspectEngine(name, true, current, cfg)
	if command == "info" {
		printEngineInfo(r, current, cfg, cfgErr, rpcErr, install)
		return nil
	}
	return doctor(r, path, install, cfgErr, rpcErr)
}

func installCommand(name string) string {
	return "brew install dojou-dev/tap/" + name + "-server-macos"
}

func useEngine(path, name string, current *api.Runtime, rpcErr error) error {
	var executable string
	switch name {
	case "mozc":
		executable = mozc.Executable()
	case "karukan":
		executable, _ = karukan.Executable()
	}
	if executable == "" {
		return fmt.Errorf("%s is not installed. Run: %s", name, installCommand(name))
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

func printEngines(current *api.Runtime, cfg config, cfgErr, rpcErr error) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "  ENGINE\tVERSION\tSTATUS")
	for _, name := range supportedEngines {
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
		if check.Failed() {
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
	for _, c := range r.Checks {
		fmt.Printf("%-5s %s\n", c.Level, c.Message)
	}
	if r.Failed() {
		return fmt.Errorf("%s checks failed", name)
	}
	if r.Ready == nil || r.Cached {
		fmt.Println("\nRuntime readiness unverified.")
	} else {
		fmt.Printf("\n%s is ready for input.\n", name)
	}
	return nil
}
