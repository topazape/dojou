package mozc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dojou-dev/dojou/internal/dictionary"
	"github.com/dojou-dev/dojou/internal/fileio"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	managedName        = "dojou"
	managedID          = 0x646f6a6f752d7631
	maxEntries         = 1_000_000
	maxDictionaryBytes = 512 << 20
)

// The numbers follow UserDictionary.PosType in Mozc's user_dictionary_storage.proto.
// Keep this mapping at the Mozc boundary so stored TSVs remain portable.
var mozcPOS = [...]string{
	"品詞なし", "名詞", "短縮よみ", "サジェストのみ", "固有名詞",
	"人名", "姓", "名", "組織", "地名",
	"名詞サ変", "名詞形動", "数", "アルファベット", "記号",
	"顔文字", "副詞", "連体詞", "接続詞", "感動詞",
	"接頭語", "助数詞", "接尾一般", "接尾人名", "接尾地名",
	"動詞ワ行五段", "動詞カ行五段", "動詞サ行五段", "動詞タ行五段", "動詞ナ行五段",
	"動詞マ行五段", "動詞ラ行五段", "動詞ガ行五段", "動詞バ行五段", "動詞ハ行四段",
	"動詞一段", "動詞カ変", "動詞サ変", "動詞ザ変", "動詞ラ変",
	"形容詞", "終助詞", "句読点", "独立語", "抑制単語",
}

type mozcKey struct {
	reading string
	word    string
	pos     uint64
}

// ValidateDictionary checks that the entries can be stored as a Mozc dictionary.
func ValidateDictionary(entries []dictionary.Entry) error {
	_, err := mozcDictionary(entries)
	return err
}

func mozcDictionary(entries []dictionary.Entry) ([]byte, error) {
	posTypes := make(map[string]uint64, len(mozcPOS))
	for number, name := range mozcPOS {
		posTypes[name] = uint64(number)
	}
	dict := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), managedID)
	dict = protowire.AppendString(protowire.AppendTag(dict, 3, protowire.BytesType), managedName)
	seen := make(map[mozcKey]struct{})
	for index, entry := range entries {
		posName, locale, _ := strings.Cut(entry.POS, ":")
		pos, ok := posTypes[posName]
		if !ok {
			return nil, fmt.Errorf("entry %d: unsupported Mozc part of speech", index+1)
		}
		reading := strings.Map(func(r rune) rune {
			if r >= 'ァ' && r <= 'ヶ' {
				return r - ('ァ' - 'ぁ')
			}
			return r
		}, norm.NFC.String(width.Fold.String(entry.Reading)))
		if len(reading) > 300 || len(entry.Word) > 300 || len(entry.Comment) > 300 {
			return nil, fmt.Errorf("entry %d: Mozc reading, word and comment are limited to 300 bytes each", index+1)
		}
		key := mozcKey{reading: reading, word: entry.Word, pos: pos}
		if _, ok := seen[key]; ok {
			continue
		}
		if len(seen) == maxEntries {
			return nil, errors.New("Mozc dictionary exceeds 1,000,000 unique entries")
		}
		seen[key] = struct{}{}
		word := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), reading)
		word = protowire.AppendString(protowire.AppendTag(word, 2, protowire.BytesType), entry.Word)
		if entry.Comment != "" {
			word = protowire.AppendString(protowire.AppendTag(word, 4, protowire.BytesType), entry.Comment)
		}
		word = protowire.AppendVarint(protowire.AppendTag(word, 5, protowire.VarintType), pos)
		if locale != "" {
			word = protowire.AppendString(protowire.AppendTag(word, 12, protowire.BytesType), locale)
		}
		dict = protowire.AppendBytes(protowire.AppendTag(dict, 4, protowire.BytesType), word)
	}
	return dict, nil
}

// rewriteMozcStorage preserves untouched dictionaries and unknown storage fields byte for byte.
func rewriteMozcStorage(old, managed []byte) ([]byte, error) {
	var updated []byte
	dictionaries := 0
	for len(old) != 0 {
		tag, kind, n := protowire.ConsumeField(old)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		if tag == 2 && kind == protowire.BytesType {
			_, _, header := protowire.ConsumeTag(old[:n])
			body, _ := protowire.ConsumeBytes(old[header:n])
			name, id, err := mozcIdentity(body)
			if err != nil {
				return nil, err
			}
			if name == managedName && id == managedID {
				old = old[n:]
				continue
			}
			if name == managedName || id == managedID {
				return nil, errors.New("existing Mozc dictionary conflicts with dojou's managed dictionary")
			}
			dictionaries++
		}
		updated = append(updated, old[:n]...)
		old = old[n:]
	}
	if managed != nil {
		if dictionaries >= 100 {
			return nil, errors.New("Mozc user dictionary limit reached")
		}
		updated = protowire.AppendBytes(protowire.AppendTag(updated, 2, protowire.BytesType), managed)
	}
	if len(updated) > maxDictionaryBytes {
		return nil, errors.New("updated Mozc storage exceeds 512 MiB")
	}
	return updated, nil
}

func mozcIdentity(data []byte) (name string, id uint64, err error) {
	for len(data) != 0 {
		tag, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return "", 0, protowire.ParseError(n)
		}
		_, _, header := protowire.ConsumeTag(data[:n])
		switch {
		case tag == 1 && kind == protowire.VarintType:
			id, _ = protowire.ConsumeVarint(data[header:n])
		case tag == 3 && kind == protowire.BytesType:
			name, _ = protowire.ConsumeString(data[header:n])
		}
		data = data[n:]
	}
	return name, id, nil
}

func syncDictionary(profile string, entries []dictionary.Entry, reload func() error) error {
	var managed []byte
	if len(entries) != 0 {
		var err error
		managed, err = mozcDictionary(entries)
		if err != nil {
			return err
		}
	}
	// Match Mozc's ProcessMutex record lock for user_dictionary.db.
	fd, err := syscall.Open(filepath.Join(profile, ".user_dictionary.db.lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return fmt.Errorf("open Mozc dictionary lock: %w", err)
	}
	defer syscall.Close(fd)
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: int16(os.SEEK_SET)}
	if err := syscall.FcntlFlock(uintptr(fd), syscall.F_SETLK, &lock); err != nil {
		return fmt.Errorf("lock Mozc dictionary: %w", err)
	}
	path := filepath.Join(profile, "user_dictionary.db")
	info, err := os.Lstat(path)
	existed := err == nil
	var previous []byte
	mode := os.FileMode(0600)
	switch {
	case existed:
		if !info.Mode().IsRegular() {
			return errors.New("Mozc dictionary is not a regular file")
		}
		mode = info.Mode().Perm()
		previous, err = fileio.ReadRegular(path, maxDictionaryBytes)
		if err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	updated, err := rewriteMozcStorage(previous, managed)
	if err != nil {
		return fmt.Errorf("prepare Mozc dictionary: %w", err)
	}
	if bytes.Equal(updated, previous) {
		return reload()
	}
	if err := fileio.Replace(path, updated, mode); err != nil {
		return err
	}
	if err := reload(); err != nil {
		var restore error
		if existed {
			restore = fileio.Replace(path, previous, mode)
		} else {
			restore = os.Remove(path)
		}
		if restore == nil {
			restore = reload()
		}
		if restore != nil {
			return errors.Join(err, fmt.Errorf("restore previous Mozc dictionary: %w", restore))
		}
		return err
	}
	return nil
}

// SyncDictionary replaces the managed dictionary and reloads it through Mozc IPC.
func SyncDictionary(ctx context.Context, profile string, entries []dictionary.Entry, call func(context.Context, []byte) ([]byte, error)) error {
	return syncDictionary(profile, entries, func() error { return reload(ctx, call) })
}

func reload(ctx context.Context, call func(context.Context, []byte) ([]byte, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// commands.Input.type = RELOAD_AND_WAIT (15).
	request := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 15)
	data, err := call(ctx, request)
	if err != nil {
		return fmt.Errorf("reload Mozc dictionary: %w", err)
	}
	hasID := false
	for len(data) != 0 {
		tag, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return fmt.Errorf("decode Mozc reload response: %w", protowire.ParseError(n))
		}
		if kind == protowire.VarintType {
			switch tag {
			case 1: // commands.Output.id is set for sessionless responses.
				hasID = true
			case 11: // commands.Output.error_code
				_, _, header := protowire.ConsumeTag(data[:n])
				if code, _ := protowire.ConsumeVarint(data[header:n]); code != 0 {
					return fmt.Errorf("Mozc rejected dictionary reload (code %d)", code)
				}
			}
		}
		data = data[n:]
	}
	if !hasID {
		return errors.New("invalid Mozc reload response: missing session ID")
	}
	return nil
}
