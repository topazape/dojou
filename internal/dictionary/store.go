// Package dictionary stores the source TSV files independently of their engine representation.
package dictionary

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxTSVBytes is the maximum size of a source dictionary.
	MaxTSVBytes        = 512 << 20
	maxDictionaryBytes = MaxTSVBytes
)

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
	if err := availableName(path); err != nil {
		return err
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

func availableName(local string) error {
	for _, filename := range []string{local, gitPath(local)} {
		if _, err := os.Lstat(filename); err == nil {
			return errors.New("dictionary name is already registered")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s Store) Remove(name string) error {
	local, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(local); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(gitPath(local))
}

func (s Store) List() ([]string, error) {
	files, err := os.ReadDir(string(s))
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var names []string
	for _, file := range files {
		name, ok := strings.CutSuffix(file.Name(), gitSuffix)
		if !ok {
			name, ok = strings.CutSuffix(file.Name(), ".tsv")
		}
		if !ok || !packageName.MatchString(name) || !file.Type().IsRegular() {
			continue
		}
		if seen[name] {
			return nil, fmt.Errorf("multiple snapshots for dictionary %q", name)
		}
		seen[name] = true
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (s Store) Entries() ([]Entry, error) {
	entries, _, err := s.snapshot()
	return entries, err
}

func (s Store) snapshot() ([]Entry, map[string]gitRevision, error) {
	names, err := s.List()
	if err != nil {
		return nil, nil, err
	}
	revisions := make(map[string]gitRevision)
	var all []Entry
	for _, name := range names {
		local, _ := s.path(name)
		metadata, data, err := loadGitTSV(gitPath(local), true)
		if err == nil {
			revisions[name] = metadata
		} else if errors.Is(err, os.ErrNotExist) {
			data, err = readDictionary(local)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("dictionary %q: %w", name, err)
		}
		entries, err := parseTSV(data)
		if err != nil {
			return nil, nil, fmt.Errorf("dictionary %q: %w", name, err)
		}
		all = append(all, entries...)
	}
	return all, revisions, nil
}

// Sync records which Git snapshots were applied after the engine update succeeds.
func (s Store) Sync(apply func([]Entry) error) error {
	entries, revisions, err := s.snapshot()
	if err != nil {
		return err
	}
	receipt := s.receiptPath()
	// Invalidate the old receipt before touching Mozc so an interrupted sync
	// cannot report an outdated revision as still applied.
	if err := os.Remove(receipt); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := apply(entries); err != nil {
		return err
	}
	if len(revisions) == 0 {
		return nil
	}
	data, err := json.Marshal(revisions)
	if err != nil {
		return err
	}
	if err := replaceFile(receipt, data, 0600); err != nil {
		return fmt.Errorf("dictionary applied, but could not record Git revisions: %w", err)
	}
	return nil
}

func readDictionary(path string) ([]byte, error) {
	return readBoundedDictionary(path, maxDictionaryBytes)
}

func readBoundedDictionary(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, fmt.Errorf("%s: expected a regular dictionary file within the size limit", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s: dictionary exceeds the size limit", path)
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
