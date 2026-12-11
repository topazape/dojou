package conversion

import (
	"context"
	"path/filepath"
	"testing"

	api "github.com/topazape/dojou/api/imev1"
	"google.golang.org/protobuf/proto"
)

func TestLiveConversionSettingsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "live-conversion")
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Set(context.Background(), &api.LiveConversionSetting{Enabled: proto.Bool(false)}); err != nil {
		t.Fatal(err)
	}
	settings, err = LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := settings.Set(context.Background(), &api.LiveConversionSetting{Enabled: proto.Bool(true), InitializeOnly: true})
	if err != nil || got.Enabled == nil || got.GetEnabled() {
		t.Fatalf("migration overwrote the saved preference: %v, %v", got, err)
	}
}
