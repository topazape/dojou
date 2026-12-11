package dictionary

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitPackageUpdateAndSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := gitCommand(ctx, repo, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet", "--initial-branch=main")
	commit := func(tsv string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "words.tsv"), []byte(tsv), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "words.tsv")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid",
			"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Update fixture")
		return git("rev-parse", "HEAD")
	}

	store := Store(t.TempDir())
	unlock, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	source := GitSource{URL: repo, Ref: "refs/heads/main", Path: "words.tsv"}
	first := commit("どじょう\t初回\t名詞\n")
	if err := store.AddGit(ctx, "example", source); err != nil {
		t.Fatal(err)
	}
	check := func(revision, applied string) {
		t.Helper()
		packages, err := store.Packages()
		if err != nil || len(packages) != 1 {
			t.Fatalf("list packages: %v, %v", packages, err)
		}
		pkg := packages[0]
		if pkg.Source == nil || *pkg.Source != source || pkg.Revision != revision || pkg.Applied != applied {
			t.Fatalf("unexpected revision state: %+v", pkg)
		}
	}
	syncWord := func(word string) {
		t.Helper()
		if err := store.Sync(func(entries []Entry) error {
			if len(entries) != 1 || entries[0].Word != word {
				t.Fatalf("unexpected entries: %v", entries)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(first, "")
	syncWord("初回")
	check(first, first)

	second := commit("どじょう\t更新\t名詞\n")
	if err := store.UpdateGit(ctx, "example"); err != nil {
		t.Fatal(err)
	}
	check(second, first)
	syncWord("更新")
	check(second, second)

	commit("どじょう\t無効\t不明な品詞\n")
	if err := store.UpdateGit(ctx, "example"); err == nil {
		t.Fatal("invalid update was accepted")
	}
	check(second, second)
	pinned := source
	pinned.Ref = first
	metadata, data, err := fetchGitTSV(ctx, pinned)
	if err != nil || metadata.Revision != first || !strings.Contains(string(data), "初回") {
		t.Fatalf("could not reproduce a pinned snapshot: %s, %v", metadata.Revision, err)
	}

	rejected := errors.New("apply failed")
	if err := store.Sync(func([]Entry) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatalf("expected sync failure, got %v", err)
	}
	check(second, "")
	if err := store.Remove("example"); err != nil {
		t.Fatal(err)
	}
	if packages, err := store.Packages(); err != nil || len(packages) != 0 {
		t.Fatalf("removed package still listed: %v, %v", packages, err)
	}
}
