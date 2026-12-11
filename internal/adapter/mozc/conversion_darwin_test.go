//go:build darwin && arm64

package mozc

import (
	"context"
	"os"
	"testing"
	"time"

	api "github.com/topazape/dojou/api/imev1"
)

func TestConversionMozc(t *testing.T) {
	if os.Getenv("DOJOU_TEST_MOZC") != "1" {
		t.Skip("set DOJOU_TEST_MOZC=1 with the Mozc LaunchAgent registered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := (ConversionEngine{Call: Call}).Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	for _, key := range "kanji" {
		if _, err := session.Apply(ctx, applyKey(characterKey(string(key))), false); err != nil {
			t.Fatal(err)
		}
	}
	space := applyKey(namedKey(api.NamedKey_KEY_SPACE))
	first, err := session.Apply(ctx, space, false)
	if err != nil {
		t.Fatal(err)
	}
	preedit := first.GetDisplay().GetPreedit()
	if !first.GetConsumed() || preedit.GetText() == "" || preedit == nil || preedit.FocusedClause == nil {
		t.Fatalf("first Space did not start conversion: %v", first)
	}

	second, err := session.Apply(ctx, space, false)
	if err != nil {
		t.Fatal(err)
	}
	if !second.GetConsumed() || len(second.GetDisplay().GetCandidates().GetItems()) == 0 {
		t.Fatalf("second Space did not show candidates: %v", second)
	}
}
