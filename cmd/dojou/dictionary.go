//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/adrg/xdg"
	"github.com/topazape/dojou/api/dictionaryv1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

func runDictionary(args []string, socket string) error {
	const usage = "usage: dojou dict add <name> <file.tsv> | add <name> --git <URL> --ref <ref> --path <TSV> | list | update <name> | remove <name> | sync"
	if len(args) == 0 {
		return errors.New(usage)
	}
	gitAdd := len(args) == 8 && args[0] == "add" && args[2] == "--git" && args[4] == "--ref" && args[6] == "--path"
	expected := map[string]int{"add": 3, "list": 1, "update": 2, "remove": 2, "sync": 1}
	if len(args) != expected[args[0]] && !gitAdd {
		return errors.New(usage)
	}

	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	client := dictionaryv1.NewDictionaryClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch args[0] {
	case "add":
		if gitAdd {
			_, err := client.AddGit(ctx, &dictionaryv1.AddGitRequest{
				Name:   args[1],
				Source: &dictionaryv1.GitSource{Url: args[3], Ref: args[5], Path: args[7]},
			})
			return err
		}
		return uploadDictionary(ctx, client, args[1], args[2])
	case "update":
		_, err := client.Update(ctx, &dictionaryv1.PackageName{Name: args[1]})
		return err
	case "remove":
		_, err := client.Remove(ctx, &dictionaryv1.PackageName{Name: args[1]})
		return err
	case "list":
		result, err := client.List(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Dictionary directory: %s\n", result.GetDirectory())
		for _, pkg := range result.GetPackages() {
			source := pkg.GetSource()
			if source == nil {
				fmt.Println(pkg.GetName())
				continue
			}
			applied := pkg.GetAppliedRevision()
			if applied == "" {
				applied = "-"
			}
			fmt.Printf("%s\tgit=%s\tref=%s\tpath=%s\tfetched=%s\tapplied=%s\n",
				pkg.GetName(), source.GetUrl(), source.GetRef(), source.GetPath(), pkg.GetFetchedRevision(), applied)
		}
	case "sync":
		_, err := client.Sync(ctx, &emptypb.Empty{})
		return err
	}
	return nil
}

func uploadDictionary(ctx context.Context, client dictionaryv1.DictionaryClient, name, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular TSV file")
	}
	stream, err := client.AddLocal(ctx)
	if err != nil {
		return err
	}
	err = stream.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Name{Name: name}})
	buf := make([]byte, 64<<10)
	for err == nil {
		n, readErr := file.Read(buf)
		if n != 0 {
			err = stream.Send(&dictionaryv1.AddLocalRequest{Part: &dictionaryv1.AddLocalRequest_Tsv{Tsv: buf[:n]}})
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return readErr
			}
			break
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	_, err = stream.CloseAndRecv()
	return err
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
