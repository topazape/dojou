//go:build darwin && arm64

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"github.com/dojou-dev/dojou/internal/fileio"
)

func readSelection(path string) (config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(defaultConfig)
	} else if err != nil {
		return config{}, err
	}
	return parseConfig(path, data)
}

// Match a single string assignment, retaining indentation, comments and line endings.
// Validate the entire edited document with the same decoder used by serve.
var engineAssignment = regexp.MustCompile(`(?mi)^[ \t]*(?:engine|"engine"|'engine')[ \t]*=[ \t]*("""(?s:.*?)"""|'''(?s:.*?)'''|"[^"\r\n]*"|'[^'\r\n]*')[ \t]*(?:#[^\n]*)?\r?$`)

func editSelection(path string, data []byte, name string) ([]byte, error) {
	cfg, err := parseConfig(path, data)
	if err != nil {
		return nil, err
	}
	if cfg.Engine == name {
		return data, nil
	}
	cfg.Engine = name
	bom := []byte{0xef, 0xbb, 0xbf}
	prefix := data[:len(data)-len(bytes.TrimPrefix(data, bom))]
	body := data[len(prefix):]
	value := strconv.Quote(name)
	var edited []byte
	if match := engineAssignment.FindSubmatchIndex(body); match != nil {
		edited = append(edited, data[:len(prefix)+match[2]]...)
		edited = append(edited, value...)
		edited = append(edited, body[match[3]:]...)
	} else {
		newline := "\n"
		if bytes.Contains(body, []byte("\r\n")) {
			newline = "\r\n"
		}
		edited = append(edited, prefix...)
		edited = append(edited, "engine = "+value+newline...)
		edited = append(edited, body...)
	}
	check, err := parseConfig(path, edited)
	if err != nil || check != cfg {
		return nil, fmt.Errorf("cannot safely update engine in %s", path)
	}
	return edited, nil
}

func selectEngine(path, name string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		path = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Lock the parent across read/modify/rename, even when config.toml is absent.
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		data, err := editSelection(path, []byte(defaultConfig), name)
		if err != nil {
			return err
		}
		return publishConfig(path, data)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("expected a regular configuration file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	edited, err := editSelection(path, data, name)
	if err != nil || bytes.Equal(edited, data) {
		return err
	}
	return fileio.Replace(path, edited, info.Mode().Perm())
}
