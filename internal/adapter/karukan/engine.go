package karukan

import (
	"context"
	"sync"
	"unicode/utf8"

	runtimeapi "github.com/dojou-dev/dojou/api/enginev1"
	api "github.com/dojou-dev/dojou/api/imev1"
	settings "github.com/dojou-dev/dojou/api/settingsv1"
	"github.com/dojou-dev/dojou/internal/conversion"
	management "github.com/dojou-dev/dojou/internal/engine"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type engine struct {
	mu         sync.Mutex
	active     bool
	lastFailed bool
	model      string
	version    string
	binary     string
	child      *process
}

func Register(ctx context.Context, server grpc.ServiceRegistrar, configPath string) (func(), error) {
	binary, err := Executable()
	if err != nil {
		return nil, err
	}
	e := &engine{binary: binary}
	if err := e.initialize(ctx); err != nil {
		return nil, err
	}
	runtimeapi.RegisterEngineServer(server, &management.Service{ConfigPath: configPath, Inspect: e.current})
	api.RegisterInputMethodServer(server, conversion.NewServer(e))
	settings.RegisterEngineSettingsServer(server, engineSettings{})
	return e.shutdown, nil
}

type engineSettings struct {
	settings.UnimplementedEngineSettingsServer
}

func (engineSettings) Get(context.Context, *emptypb.Empty) (*settings.Settings, error) {
	return &settings.Settings{}, nil
}

func (e *engine) initialize(ctx context.Context) error {
	p, err := start(e.binary)
	if err != nil {
		return status.Errorf(codes.Unavailable, "start karukan-imserver: %v", err)
	}
	var init struct {
		Version       int    `json:"protocol_version"`
		EngineVersion string `json:"engine_version"`
		Model         string `json:"model_name"`
	}
	if err := p.call(ctx, "init", struct{}{}, &init); err != nil {
		p.stop()
		return err
	}
	if init.Version != 1 {
		p.stop()
		return status.Errorf(codes.Unavailable, "unsupported Karukan protocol version %d", init.Version)
	}
	e.lastFailed = false
	e.version = init.EngineVersion
	e.model = init.Model
	e.child = p
	return nil
}

func (e *engine) shutdown() {
	if e.child != nil {
		e.child.stop()
		e.child = nil
		e.active = false
	}
}

func (e *engine) Open(ctx context.Context) (conversion.Session, error) {
	e.mu.Lock()
	var err error
	if e.child == nil {
		err = e.initialize(ctx)
	}
	e.active = err == nil
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s := &session{engine: e}
	// An idle child can exit between focus changes. Confirm it is ready before
	// returning a context to the client.
	if err := s.reset(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

type session struct {
	engine  *engine
	preedit *api.Preedit
	panel   *api.CandidatePanel
}

func (s *session) call(ctx context.Context, method string, params, out any) error {
	s.engine.mu.Lock()
	defer s.engine.mu.Unlock()
	if s.engine.child == nil {
		return status.Error(codes.Unavailable, "karukan-imserver disconnected")
	}
	err := s.engine.child.call(ctx, method, params, out)
	s.engine.lastFailed = err != nil
	if err != nil {
		s.engine.shutdown()
	}
	return err
}

func (s *session) setSurrounding(ctx context.Context, before, after string) error {
	params := struct {
		Text   string `json:"text"`
		Cursor int    `json:"cursor_pos"`
	}{before + after, utf8.RuneCountInString(before)}
	return s.call(ctx, "set_surrounding_text", params, &struct{}{})
}

func (s *session) Close(ctx context.Context) error {
	err := s.reset(ctx)
	s.engine.mu.Lock()
	s.engine.active = false
	s.engine.mu.Unlock()
	return err
}

func (s *session) reset(ctx context.Context) error {
	s.preedit, s.panel = nil, nil
	if err := s.call(ctx, "reset", struct{}{}, &struct{}{}); err != nil {
		return err
	}
	return s.setSurrounding(ctx, "", "")
}

func (s *session) Apply(ctx context.Context, req *api.ApplyRequest) (*api.ApplyResponse, error) {
	var method string
	var params any = struct{}{}
	switch input := req.Input.(type) {
	case *api.ApplyRequest_Key:
		key, ok := mapKey(input.Key)
		if !ok {
			return s.response(false, nil), nil
		}
		method, params = "process_key", key
	case *api.ApplyRequest_Commit:
		method = "commit"
	case *api.ApplyRequest_Reset_:
		if err := s.reset(ctx); err != nil {
			return nil, err
		}
		return s.response(true, nil), nil
	case *api.ApplyRequest_AcceptCandidate:
		id := input.AcceptCandidate.GetId()
		if input.AcceptCandidate == nil || uint64(id) >= uint64(len(s.panel.GetItems())) {
			return nil, status.Error(codes.FailedPrecondition, "candidate is not displayed")
		}
		method, params = "select_candidate", map[string]uint32{"page_index": id}
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown input")
	}
	if surrounding := req.Surrounding; surrounding != nil {
		if err := s.setSurrounding(ctx, surrounding.GetBefore(), surrounding.GetAfter()); err != nil {
			return nil, err
		}
	}
	var result struct {
		Consumed *bool
		Actions  []action
	}
	if err := s.call(ctx, method, params, &result); err != nil {
		return nil, err
	}
	if result.Consumed == nil || result.Actions == nil {
		return nil, status.Error(codes.Unavailable, "incomplete Karukan action response")
	}
	var committed []string
	for _, a := range result.Actions {
		switch a.Type {
		case "commit":
			s.preedit = nil
			if a.Text != "" {
				committed = append(committed, a.Text)
			}
		case "update_preedit":
			s.preedit = a.preedit()
		case "show_candidates":
			s.panel = a.panel()
		case "hide_candidates":
			s.panel = nil
		}
	}
	return s.response(*result.Consumed, committed), nil
}

func (s *session) response(consumed bool, committed []string) *api.ApplyResponse {
	return &api.ApplyResponse{Consumed: consumed, CommittedText: committed,
		Display: &api.DisplayState{Preedit: s.preedit, Candidates: s.panel}}
}
