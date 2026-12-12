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
	profile := t.TempDir()
	source := GitSource{URL: repo, Ref: "refs/heads/main", Path: "words.tsv"}
	validate := func(entries []Entry) error {
		for _, entry := range entries {
			if entry.POS != "名詞" {
				return errors.New("unsupported test part of speech")
			}
		}
		return nil
	}
	first := commit("どじょう\t初回\t名詞\n")
	if err := store.AddGit(ctx, "example", source, validate); err != nil {
		t.Fatal(err)
	}
	check := func(revision, applied string) {
		t.Helper()
		packages, err := store.Packages(profile)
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
		if err := store.Sync(profile, func(entries []Entry) error {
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
	if err := store.UpdateGit(ctx, "example", validate); err != nil {
		t.Fatal(err)
	}
	check(second, first)
	syncWord("更新")
	check(second, second)

	commit("どじょう\t無効\t不明な品詞\n")
	if err := store.UpdateGit(ctx, "example", validate); err == nil {
		t.Fatal("invalid update was accepted")
	}
	check(second, second)
	pinned := source
	pinned.Ref = first
	metadata, data, err := fetchGitTSV(ctx, pinned, validate)
	if err != nil || metadata.Revision != first || !strings.Contains(string(data), "初回") {
		t.Fatalf("could not reproduce a pinned snapshot: %s, %v", metadata.Revision, err)
	}

	rejected := errors.New("apply failed")
	if err := store.Sync(profile, func([]Entry) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatalf("expected sync failure, got %v", err)
	}
	check(second, "")
	if err := store.Remove("example"); err != nil {
		t.Fatal(err)
	}
	if packages, err := store.Packages(profile); err != nil || len(packages) != 0 {
		t.Fatalf("removed package still listed: %v, %v", packages, err)
	}
}

func TestGitUpdateAllowsListAndRejectsConcurrentChange(t *testing.T) {
	for _, change := range []string{"remove", "replace"} {
		t.Run(change, func(t *testing.T) {
			store := Store(t.TempDir())
			ctx := context.Background()
			original := gitRevision{Revision: strings.Repeat("a", 40)}
			replacement := gitRevision{Revision: strings.Repeat("b", 40)}
			fetched := gitRevision{Revision: strings.Repeat("c", 40)}
			data := []byte("どじょう\t土壌\t名詞\n")
			path, err := store.path("project")
			if err != nil {
				t.Fatal(err)
			}
			file := gitPath(path)
			if err := saveGitTSV(ctx, file, original, data); err != nil {
				t.Fatal(err)
			}
			profile := t.TempDir()
			err = store.updateGit(ctx, "project", func(context.Context, GitSource) (gitRevision, []byte, error) {
				unlock, err := store.Lock()
				if err != nil {
					t.Fatalf("store was locked during fetch: %v", err)
				}
				defer unlock()
				packages, err := store.Packages(profile)
				if err != nil || len(packages) != 1 || packages[0].Revision != original.Revision {
					t.Fatalf("list during fetch: %v, %v", packages, err)
				}
				if change == "remove" {
					return fetched, data, store.Remove("project")
				}
				return fetched, data, saveGitTSV(ctx, file, replacement, data)
			})
			if err == nil || !strings.Contains(err.Error(), "changed during Git update") {
				t.Fatalf("expected a conflicting update, got %v", err)
			}
			packages, err := store.Packages(profile)
			if err != nil {
				t.Fatal(err)
			}
			if change == "remove" && len(packages) != 0 ||
				change == "replace" && (len(packages) != 1 || packages[0].Revision != replacement.Revision) {
				t.Fatalf("concurrent change was overwritten: %v", packages)
			}
		})
	}
}

func TestAppliedGitRevisionFollowsEngineProfile(t *testing.T) {
	profile := t.TempDir()
	first, second := Store(t.TempDir()), Store(t.TempDir())
	metadata := gitRevision{Revision: strings.Repeat("a", 40)}
	for _, store := range []Store{first, second} {
		path, err := store.path("project")
		if err != nil {
			t.Fatal(err)
		}
		if err := saveGitTSV(context.Background(), gitPath(path), metadata, []byte("どじょう\t土壌\t名詞\n")); err != nil {
			t.Fatal(err)
		}
	}
	check := func(store Store, expected string) {
		t.Helper()
		pkgs, err := store.Packages(profile)
		if err != nil || len(pkgs) != 1 || pkgs[0].Applied != expected {
			t.Fatalf("applied revision for %s: %v, %v", store, pkgs, err)
		}
	}
	sync := func(store Store) {
		t.Helper()
		if err := store.Sync(profile, func([]Entry) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	sync(first)
	check(first, metadata.Revision)
	check(second, "")
	sync(second)
	check(first, "")
	check(second, metadata.Revision)
}
