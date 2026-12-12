package mozc

import (
	"context"
	"sync"
	"time"

	api "github.com/dojou-dev/dojou/api/settingsv1"
	"github.com/dojou-dev/dojou/internal/adapter/mozc/wire"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type settingsServer struct {
	api.UnimplementedEngineSettingsServer
	call func(context.Context, []byte) ([]byte, error)
	mu   sync.Mutex // SET_CONFIG replaces all fields. Serialize read-modify-write across clients.
}

func (s *settingsServer) command(ctx context.Context, input *wire.Input) (*wire.Output, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exchange(ctx, s.call, input)
}

func (s *settingsServer) config(ctx context.Context) (*wire.Config, error) {
	out, err := s.command(ctx, &wire.Input{Type: wire.Input_GET_CONFIG.Enum()})
	if err != nil {
		return nil, err
	}
	if out.Config == nil {
		return nil, status.Error(codes.DataLoss, "Mozc returned no settings")
	}
	return out.Config, nil
}

func snapshot(cfg *wire.Config) *api.Settings {
	prefs := &api.Preferences{
		DisableLearning:   proto.Bool(cfg.GetIncognitoMode()),
		TypingCorrection:  proto.Bool(cfg.GetUseTypingCorrection()),
		MaximumCandidates: proto.Uint32(cfg.GetSuggestionsSize()),
	}
	switch cfg.GetHistoryLearningLevel() {
	case wire.Config_DEFAULT_HISTORY:
		prefs.HistoryMode = api.HistoryMode_HISTORY_MODE_LEARN.Enum()
	case wire.Config_READ_ONLY:
		prefs.HistoryMode = api.HistoryMode_HISTORY_MODE_READ_ONLY.Enum()
	case wire.Config_NO_HISTORY:
		prefs.HistoryMode = api.HistoryMode_HISTORY_MODE_DISABLED.Enum()
	}
	return &api.Settings{Preferences: prefs, CanClearHistory: true}
}

func (s *settingsServer) Get(ctx context.Context, _ *emptypb.Empty) (*api.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.config(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot(cfg), nil
}

func (s *settingsServer) Update(ctx context.Context, changes *api.Preferences) (*api.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.config(ctx)
	if err != nil {
		return nil, err
	}
	if proto.Size(changes) == 0 {
		return snapshot(cfg), nil
	}
	if len(changes.ProtoReflect().GetUnknown()) != 0 {
		return nil, status.Error(codes.Unimplemented, "unsupported preference")
	}
	if changes.DisableLearning != nil {
		cfg.IncognitoMode = changes.DisableLearning
	}
	if changes.TypingCorrection != nil {
		cfg.UseTypingCorrection = changes.TypingCorrection
	}
	if changes.MaximumCandidates != nil {
		n := changes.GetMaximumCandidates()
		if n < 1 || n > 9 {
			return nil, status.Error(codes.InvalidArgument, "maximum candidates must be between 1 and 9")
		}
		cfg.SuggestionsSize = changes.MaximumCandidates
	}
	if changes.HistoryMode != nil {
		switch changes.GetHistoryMode() {
		case api.HistoryMode_HISTORY_MODE_LEARN:
			cfg.HistoryLearningLevel = wire.Config_DEFAULT_HISTORY.Enum()
		case api.HistoryMode_HISTORY_MODE_READ_ONLY:
			cfg.HistoryLearningLevel = wire.Config_READ_ONLY.Enum()
		case api.HistoryMode_HISTORY_MODE_DISABLED:
			cfg.HistoryLearningLevel = wire.Config_NO_HISTORY.Enum()
		default:
			return nil, status.Error(codes.InvalidArgument, "unknown history mode")
		}
	}
	_, err = s.command(ctx, &wire.Input{Type: wire.Input_SET_CONFIG.Enum(), Config: cfg})
	if err != nil {
		return nil, err
	}
	return snapshot(cfg), nil
}

func (s *settingsServer) ClearHistory(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	if _, err := s.command(ctx, &wire.Input{Type: wire.Input_CLEAR_USER_HISTORY.Enum()}); err != nil {
		return nil, err
	}
	if _, err := s.command(ctx, &wire.Input{Type: wire.Input_CLEAR_USER_PREDICTION.Enum()}); err != nil {
		return nil, status.Errorf(status.Code(err), "conversion history cleared; prediction history reset could not be confirmed: %v", err)
	}
	return &emptypb.Empty{}, nil
}
