// Package dictionary stores the source TSV files independently of their engine representation.
package dictionary

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const maxDictionaryBytes = 512 << 20

var packageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

type Entry struct {
	Reading string
	Word    string
	POS     string
	Comment string
}

func parseTSV(data []byte) ([]Entry, error) {
	scanner := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	var entries []Entry
	for line := 1; scanner.Scan(); line++ {
		row := scanner.Text()
		if !utf8.ValidString(row) {
			return nil, fmt.Errorf("line %d: invalid UTF-8", line)
		}
		if row == "" || strings.HasPrefix(row, "#") {
			continue
		}
		fields := strings.Split(row, "\t")
		if len(fields) < 3 || len(fields) > 4 || fields[0] == "" || fields[1] == "" || fields[2] == "" {
			return nil, fmt.Errorf("line %d: expected reading, word, part of speech, and optional comment", line)
		}
		for _, field := range fields {
			if strings.IndexFunc(field, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("line %d: unexpected control character", line)
			}
		}
		entry := Entry{Reading: fields[0], Word: fields[1], POS: fields[2]}
		if len(fields) == 4 {
			entry.Comment = fields[3]
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read TSV: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("TSV contains no entries")
	}
	return entries, nil
}

type Store string

// Lock serializes CLI changes with an in-progress sync.
func (s Store) Lock() (func(), error) {
	if err := os.MkdirAll(string(s), 0700); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(string(s), ".lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("lock dojou dictionaries: %w", err)
	}
	return func() { _ = syscall.Close(fd) }, nil
}

func (s Store) path(name string) (string, error) {
	if !packageName.MatchString(name) {
		return "", errors.New("invalid dictionary name: use 1–64 ASCII letters, digits, hyphens or underscores, starting with a letter or digit")
	}
	return filepath.Join(string(s), name+".tsv"), nil
}

func (s Store) Add(name, source string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("dictionary %q is already registered", name)
	}
	data, err := readDictionary(source)
	if err != nil {
		return err
	}
	if _, err := parseTSV(data); err != nil {
		return err
	}
	return replaceFile(path, data, 0600)
}

func (s Store) Remove(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

func (s Store) List() ([]string, error) {
	files, err := os.ReadDir(string(s))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, file := range files {
		name, ok := strings.CutSuffix(file.Name(), ".tsv")
		if ok && packageName.MatchString(name) && file.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s Store) Entries() ([]Entry, error) {
	names, err := s.List()
	if err != nil {
		return nil, err
	}
	var all []Entry
	for _, name := range names {
		data, err := readDictionary(filepath.Join(string(s), name+".tsv"))
		if err != nil {
			return nil, err
		}
		entries, err := parseTSV(data)
		if err != nil {
			return nil, fmt.Errorf("dictionary %q: %w", name, err)
		}
		all = append(all, entries...)
	}
	return all, nil
}

func readDictionary(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxDictionaryBytes {
		return nil, fmt.Errorf("%s: expected a regular dictionary file up to 512 MiB", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxDictionaryBytes+1))
	if len(data) > maxDictionaryBytes {
		return nil, fmt.Errorf("%s: dictionary exceeds 512 MiB", path)
	}
	return data, err
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".dojou-dictionary-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
