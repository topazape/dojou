package dictionary

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestLocalPackagesAndMozcSync(t *testing.T) {
	store := Store(filepath.Join(t.TempDir(), "packages"))
	unlock, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	source := filepath.Join(t.TempDir(), "words.tsv")
	if err := os.WriteFile(source, []byte("\xef\xbb\xbf# comment\r\nドジョウ\t土壌\t名詞\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two"} {
		if err := store.Add(name, source); err != nil {
			t.Fatal(err)
		}
	}
	entries, _, err := store.snapshot()
	if err != nil || len(entries) != 2 {
		t.Fatalf("read registered dictionaries: entries=%d, err=%v", len(entries), err)
	}

	profile := t.TempDir()
	path := filepath.Join(profile, "user_dictionary.db")
	other := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "personal")
	existing := protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), other)
	if err := os.WriteFile(path, existing, 0600); err != nil {
		t.Fatal(err)
	}
	checkSync := func(entries []Entry) []byte {
		t.Helper()
		if err := SyncMozc(profile, entries, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		out, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := checkSync(entries)
	if !bytes.HasPrefix(first, existing) || bytes.Count(first, []byte("どじょう")) != 1 {
		t.Fatal("sync failed to preserve the existing dictionary or deduplicate and normalize the managed entry")
	}
	if !bytes.Equal(checkSync(entries), first) {
		t.Fatal("sync is not idempotent")
	}

	reloadErr := errors.New("reload failed")
	reloadCalls := 0
	err = SyncMozc(profile, nil, func() error {
		reloadCalls++
		if reloadCalls == 1 {
			return reloadErr
		}
		return nil
	})
	if !errors.Is(err, reloadErr) || reloadCalls != 2 {
		t.Fatalf("expected failed reload and reload after rollback, got %v, %d calls", err, reloadCalls)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, first) {
		t.Fatalf("previous dictionary was not restored: %v", err)
	}
	for _, name := range []string{"one", "two"} {
		if err := store.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	entries, _, err = store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(checkSync(entries), existing) {
		t.Fatal("removing all packages changed the existing dictionary")
	}
}

func TestInvalidMozcSyncKeepsStorage(t *testing.T) {
	profile := t.TempDir()
	path := filepath.Join(profile, "user_dictionary.db")
	previous := []byte{0x08, 0x01}
	if err := os.WriteFile(path, previous, 0600); err != nil {
		t.Fatal(err)
	}
	err := SyncMozc(profile, []Entry{{Reading: "なまえ", Word: "名前", POS: "unknown"}}, func() error {
		t.Fatal("invalid input must not request reload")
		return nil
	})
	if err == nil {
		t.Fatal("invalid part of speech was accepted")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, previous) {
		t.Fatalf("validation changed the dictionary: %v", err)
	}
}
