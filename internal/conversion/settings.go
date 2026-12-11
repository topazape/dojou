package conversion

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	api "github.com/topazape/dojou/api/imev1"
	"github.com/topazape/dojou/internal/fileio"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type Settings struct {
	api.UnimplementedConversionSettingsServer
	mu    sync.Mutex
	path  string
	value *bool
}

func LoadSettings(path string) (*Settings, error) {
	settings := &Settings{path: path}
	if path == "" {
		return settings, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	value, err := strconv.ParseBool(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, err
	}
	settings.value = &value
	return settings, nil
}

func (s *Settings) enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value != nil && *s.value
}

func (s *Settings) Get(context.Context, *emptypb.Empty) (*api.LiveConversionSetting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &api.LiveConversionSetting{Enabled: s.value}, nil
}

func (s *Settings) Set(_ context.Context, req *api.LiveConversionSetting) (*api.LiveConversionSetting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Enabled == nil {
		return nil, status.Error(codes.InvalidArgument, "enabled is required")
	}
	if req.InitializeOnly && s.value != nil {
		return &api.LiveConversionSetting{Enabled: s.value}, nil
	}
	if s.path != "" {
		if err := writeSetting(s.path, req.GetEnabled()); err != nil {
			return nil, status.Errorf(codes.Internal, "save live conversion: %v", err)
		}
	}
	s.value = proto.Bool(req.GetEnabled())
	return &api.LiveConversionSetting{Enabled: s.value}, nil
}

func writeSetting(path string, enabled bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return fileio.Replace(path, []byte(strconv.FormatBool(enabled)+"\n"), 0600)
}
