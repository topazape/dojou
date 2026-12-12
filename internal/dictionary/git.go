package dictionary

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dojou-dev/dojou/internal/fileio"
)

const gitSuffix = ".git-tsv"

type GitSource struct {
	URL  string `json:"url"`
	Ref  string `json:"ref"`
	Path string `json:"path"`
}

type gitRevision struct {
	Source   GitSource `json:"source"`
	Revision string    `json:"revision"`
}

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(cmd.Environ(), "GIT_ALLOW_PROTOCOL=https:ssh:file", "GIT_TERMINAL_PROMPT=0")
	return cmd
}

func fetchGitTSV(ctx context.Context, source GitSource, validate func([]Entry) error) (gitRevision, []byte, error) {
	if source.URL == "" || strings.ContainsAny(source.URL, "\r\n") ||
		len(source.URL)+len(source.Ref)+len(source.Path) > 8192 {
		return gitRevision{}, nil, errors.New("invalid Git dictionary source")
	}
	if !strings.HasPrefix(source.Ref, "refs/heads/") && !strings.HasPrefix(source.Ref, "refs/tags/") && !commitID.MatchString(source.Ref) {
		return gitRevision{}, nil, errors.New("Git ref must be refs/heads/…, refs/tags/…, or a full commit ID")
	}
	if strings.ContainsAny(source.Ref, "*:\\") ||
		source.Path == "" || source.Path == "." || source.Path == ".." || path.IsAbs(source.Path) ||
		strings.HasPrefix(source.Path, "../") || path.Clean(source.Path) != source.Path ||
		strings.ContainsAny(source.Path, "\r\n\t\x00") {
		return gitRevision{}, nil, errors.New("invalid Git ref or repository-relative path")
	}

	repository, err := os.MkdirTemp("", "dojou-git-*")
	if err != nil {
		return gitRevision{}, nil, err
	}
	defer os.RemoveAll(repository)
	run := func(args ...string) ([]byte, error) {
		out, err := gitCommand(ctx, repository, args...).Output()
		if err != nil {
			return nil, fmt.Errorf("git %s failed: %w", args[0], err)
		}
		return out, nil
	}
	if !commitID.MatchString(source.Ref) {
		if _, err := run("check-ref-format", source.Ref); err != nil {
			return gitRevision{}, nil, err
		}
	}
	if _, err := run("init", "--bare", "--quiet"); err != nil {
		return gitRevision{}, nil, err
	}
	if _, err := run("fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", source.URL, source.Ref); err != nil {
		return gitRevision{}, nil, err
	}
	rawRevision, err := run("rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return gitRevision{}, nil, err
	}
	revision := strings.TrimSpace(string(rawRevision))
	if !commitID.MatchString(revision) || commitID.MatchString(source.Ref) && revision != source.Ref {
		return gitRevision{}, nil, errors.New("Git did not return the requested commit")
	}
	tree, err := run("--literal-pathspecs", "ls-tree", "-z", revision, "--", source.Path)
	if err != nil {
		return gitRevision{}, nil, err
	}
	meta, filename, ok := bytes.Cut(tree, []byte{'\t'})
	mode, objectType, _ := strings.Cut(string(meta), " ")
	if !ok || string(filename) != source.Path+"\x00" ||
		(mode != "100644" && mode != "100755") || !strings.HasPrefix(objectType, "blob ") {
		return gitRevision{}, nil, errors.New("Git dictionary path must identify a regular file")
	}
	cmd := gitCommand(ctx, repository, "cat-file", "blob", revision+":"+source.Path)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return gitRevision{}, nil, err
	}
	if err := cmd.Start(); err != nil {
		return gitRevision{}, nil, err
	}
	tsv, readErr := io.ReadAll(io.LimitReader(pipe, MaxTSVBytes+1))
	if readErr != nil || len(tsv) > MaxTSVBytes {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case readErr != nil:
		return gitRevision{}, nil, readErr
	case len(tsv) > MaxTSVBytes:
		return gitRevision{}, nil, errors.New("Git dictionary exceeds 512 MiB")
	case waitErr != nil:
		return gitRevision{}, nil, fmt.Errorf("read Git dictionary: %w", waitErr)
	}
	entries, err := parseTSV(tsv)
	if err != nil {
		return gitRevision{}, nil, err
	}
	if err := validate(entries); err != nil {
		return gitRevision{}, nil, err
	}
	return gitRevision{Source: source, Revision: revision}, tsv, nil
}

func (s Store) AddGit(ctx context.Context, name string, source GitSource, validate func([]Entry) error) error {
	local, err := s.path(name)
	if err != nil {
		return err
	}
	if err := availableName(local); err != nil {
		return err
	}
	metadata, tsv, err := fetchGitTSV(ctx, source, validate)
	if err != nil {
		return err
	}
	unlock, err := s.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := availableName(local); err != nil {
		return err
	}
	return saveGitTSV(ctx, gitPath(local), metadata, tsv)
}

func (s Store) UpdateGit(ctx context.Context, name string, validate func([]Entry) error) error {
	return s.updateGit(ctx, name, func(ctx context.Context, source GitSource) (gitRevision, []byte, error) {
		return fetchGitTSV(ctx, source, validate)
	})
}

func (s Store) updateGit(ctx context.Context, name string, fetch func(context.Context, GitSource) (gitRevision, []byte, error)) error {
	local, err := s.path(name)
	if err != nil {
		return err
	}
	file := gitPath(local)
	original, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no Git dictionary named %q", name)
	}
	if err != nil {
		return err
	}
	// Keep the original inode alive until the commit-time identity check.
	defer original.Close()
	before, err := original.Stat()
	if err != nil {
		return err
	}
	metadata, _, err := loadGitTSV(file, false)
	if err != nil {
		return err
	}
	metadata, tsv, err := fetch(ctx, metadata.Source)
	if err != nil {
		return err
	}
	unlock, err := s.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	current, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) || err == nil && !os.SameFile(before, current) {
		return fmt.Errorf("dictionary %q changed during Git update", name)
	}
	if err != nil {
		return err
	}
	return saveGitTSV(ctx, file, metadata, tsv)
}

func gitPath(local string) string {
	return strings.TrimSuffix(local, ".tsv") + gitSuffix
}

func saveGitTSV(ctx context.Context, file string, metadata gitRevision, tsv []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	header, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	// Metadata and TSV are committed by the same rename.
	return fileio.Replace(file, append(append(header, '\n'), tsv...), 0600)
}

func loadGitTSV(file string, includeTSV bool) (gitRevision, []byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return gitRevision{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return gitRevision{}, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxTSVBytes+65536 {
		return gitRevision{}, nil, errors.New("invalid Git dictionary snapshot")
	}
	reader := bufio.NewReaderSize(f, 65536)
	header, err := reader.ReadSlice('\n')
	if err != nil {
		return gitRevision{}, nil, fmt.Errorf("read Git dictionary metadata: %w", err)
	}
	var metadata gitRevision
	if err := json.Unmarshal(header, &metadata); err != nil || !commitID.MatchString(metadata.Revision) {
		return gitRevision{}, nil, errors.New("invalid Git dictionary metadata")
	}
	if !includeTSV {
		return metadata, nil, nil
	}
	tsv, err := io.ReadAll(io.LimitReader(reader, MaxTSVBytes+1))
	if len(tsv) > MaxTSVBytes {
		return gitRevision{}, nil, errors.New("Git dictionary exceeds 512 MiB")
	}
	return metadata, tsv, err
}

type Package struct {
	Name     string
	Source   *GitSource
	Revision string
	Applied  string
}

func (s Store) Packages(profile string) ([]Package, error) {
	names, err := s.List()
	if err != nil {
		return nil, err
	}
	applied, err := s.appliedRevisions(profile)
	if err != nil {
		return nil, err
	}
	var packages []Package
	for _, name := range names {
		local, _ := s.path(name)
		pkg := Package{Name: name}
		metadata, _, err := loadGitTSV(gitPath(local), false)
		if err == nil {
			pkg.Source = &metadata.Source
			pkg.Revision = metadata.Revision
			if previous, ok := applied[name]; ok && previous.Source == metadata.Source {
				pkg.Applied = previous.Revision
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		packages = append(packages, pkg)
	}
	return packages, nil
}

type syncReceipt struct {
	Store string                 `json:"store"`
	Git   map[string]gitRevision `json:"git"`
}

func receiptPath(profile string) string {
	return filepath.Join(profile, ".dojou-applied-git.json")
}

func (s Store) appliedRevisions(profile string) (map[string]gitRevision, error) {
	data, err := os.ReadFile(receiptPath(profile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt syncReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, fmt.Errorf("read applied Git revisions: %w", err)
	}
	if receipt.Store != filepath.Clean(string(s)) {
		return nil, nil
	}
	return receipt.Git, nil
}
