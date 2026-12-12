package mozc

import (
	"context"
	"strings"
	"unicode/utf8"

	api "github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/internal/adapter/mozc/wire"
	"github.com/dojou-dev/dojou/internal/conversion"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type ConversionEngine struct {
	LiveConversion bool
	Call           func(context.Context, []byte) ([]byte, error)
}

func (e ConversionEngine) Open(ctx context.Context) (conversion.Session, error) {
	s := &conversionSession{engine: e, subIndex: -1}
	out, err := s.roundTrip(ctx, &wire.Input{Type: wire.Input_CREATE_SESSION.Enum()})
	if err != nil {
		return nil, err
	}
	if out.GetId() == 0 {
		return nil, status.Error(codes.Unavailable, "Mozc returned no session")
	}
	s.id = out.GetId()
	return s, nil
}

type conversionSession struct {
	engine        ConversionEngine
	id            uint64
	last          *wire.Output
	preview       bool
	subIndex      int
	repeatedFocus int
	surrounding   *wire.Context
}

func (s *conversionSession) roundTrip(ctx context.Context, input *wire.Input) (*wire.Output, error) {
	if s.id != 0 {
		input.Id = proto.Uint64(s.id)
	}
	return exchange(ctx, s.engine.Call, input)
}

func exchange(ctx context.Context, call func(context.Context, []byte) ([]byte, error), input *wire.Input) (*wire.Output, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	data, err := proto.Marshal(input)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode Mozc input: %v", err)
	}
	data, err = call(ctx, data)
	if err != nil {
		return nil, err
	}
	out := new(wire.Output)
	if err := proto.Unmarshal(data, out); err != nil {
		return nil, status.Errorf(codes.Internal, "decode Mozc output: %v", err)
	}
	if out.Id == nil || out.GetErrorCode() != wire.Output_SESSION_SUCCESS || (input.Id != nil && input.GetId() != out.GetId()) {
		return nil, status.Error(codes.Unavailable, "Mozc session failed")
	}
	return out, nil
}

func (s *conversionSession) Close(ctx context.Context) error {
	_, err := s.roundTrip(ctx, &wire.Input{Type: wire.Input_DELETE_SESSION.Enum()})
	return err
}

func (s *conversionSession) command(ctx context.Context, kind wire.SessionCommand_CommandType, id *int32) (*wire.Output, error) {
	return s.roundTrip(ctx, &wire.Input{
		Type: wire.Input_SEND_COMMAND.Enum(), Command: &wire.SessionCommand{Type: kind.Enum(), Id: id},
	})
}

func (s *conversionSession) Apply(ctx context.Context, req *api.ApplyRequest) (*api.ApplyResponse, error) {
	if _, accept := req.Input.(*api.ApplyRequest_AcceptCandidate); !accept {
		s.updateSurrounding(req.Surrounding)
	}
	switch input := req.Input.(type) {
	case *api.ApplyRequest_Key:
		return s.handleKey(ctx, input.Key)
	case *api.ApplyRequest_AcceptCandidate:
		response, err := s.accept(ctx, input.AcceptCandidate.GetId())
		if err == nil {
			s.updateSurrounding(req.Surrounding)
		}
		return response, err
	case *api.ApplyRequest_Commit:
		return s.finish(ctx, wire.SessionCommand_SUBMIT)
	case *api.ApplyRequest_Reset_:
		return s.finish(ctx, wire.SessionCommand_RESET_CONTEXT)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown input")
	}
}

func (s *conversionSession) updateSurrounding(surrounding *api.SurroundingText) {
	if surrounding != nil {
		s.surrounding = &wire.Context{PrecedingText: surrounding.Before, FollowingText: surrounding.After}
	}
}

func (s *conversionSession) finish(ctx context.Context, kind wire.SessionCommand_CommandType) (*api.ApplyResponse, error) {
	out, err := s.command(ctx, kind, nil)
	if err != nil {
		return nil, err
	}
	s.preview, s.subIndex, s.repeatedFocus = false, -1, 0
	if kind == wire.SessionCommand_RESET_CONTEXT {
		s.last, s.surrounding = nil, nil
		return s.response(true, nil), nil
	}
	s.last = out
	return s.response(out.GetConsumed(), []string{out.GetResult().GetValue()}), nil
}

func (s *conversionSession) accept(ctx context.Context, id uint32) (*api.ApplyResponse, error) {
	panel, candidates := s.candidatePanel()
	if panel != nil {
		for index, item := range panel.Items {
			if item.Id != id || candidates[index].Id == nil {
				continue
			}
			selected, err := s.command(ctx, wire.SessionCommand_SELECT_CANDIDATE, candidates[index].Id)
			if err != nil {
				return nil, err
			}
			response, err := s.finish(ctx, wire.SessionCommand_SUBMIT)
			if err != nil {
				return nil, err
			}
			if text := selected.GetResult().GetValue(); text != "" {
				response.CommittedText = append([]string{text}, response.CommittedText...)
			}
			response.Consumed = true
			return response, nil
		}
	}
	return nil, status.Error(codes.FailedPrecondition, "candidate is not displayed")
}

func (s *conversionSession) handleKey(ctx context.Context, input *api.KeyEvent) (*api.ApplyResponse, error) {
	preedit := s.last.GetPreedit()
	key := mapKey(input, preedit != nil && preedit.HighlightedPosition != nil)
	if key == nil {
		return s.response(false, nil), nil
	}
	special := key.GetSpecialKey()
	navigation := special == wire.KeyEvent_SPACE || special == wire.KeyEvent_UP || special == wire.KeyEvent_DOWN
	window := s.last.GetCandidateWindow()
	children := window.GetSubCandidateWindow().GetCandidate()
	wrap := false
	if s.subIndex >= 0 {
		switch {
		case special == wire.KeyEvent_ENTER:
			return s.accept(ctx, children[s.subIndex].GetIndex())
		case special == wire.KeyEvent_ESCAPE || (special == wire.KeyEvent_LEFT && len(key.ModifierKeys) == 0):
			s.subIndex = -1
			return s.response(true, nil), nil
		case navigation:
			delta := 1
			if special == wire.KeyEvent_UP {
				delta = -1
			}
			s.subIndex += delta
			if s.subIndex < len(children) {
				return s.response(true, nil), nil
			}
			wrap = true
		}
		s.subIndex = -1
	} else if !s.preview && special == wire.KeyEvent_RIGHT && len(key.ModifierKeys) == 0 &&
		window != nil && window.FocusedIndex != nil && len(children) > 0 && atLastClause(preedit) {
		s.subIndex = 0
		return s.response(true, nil), nil
	}

	wasPreview := s.preview
	s.preview = false
	if wasPreview && special == wire.KeyEvent_SPACE {
		return s.response(true, nil), nil
	}

	var committed []string
	send := func(event *wire.KeyEvent) (*wire.Output, error) {
		out, err := s.roundTrip(ctx, &wire.Input{Type: wire.Input_SEND_KEY.Enum(), Key: event, Context: s.surrounding})
		s.surrounding = nil
		if text := out.GetResult().GetValue(); text != "" {
			committed = append(committed, text)
		}
		return out, err
	}

	if wasPreview && special != wire.KeyEvent_ESCAPE && special != wire.KeyEvent_ENTER &&
		special != wire.KeyEvent_UP && special != wire.KeyEvent_DOWN && len(key.ModifierKeys) == 0 {
		// A synthesized Escape edits engine state without consuming the host's context update.
		escape := &wire.Input{Type: wire.Input_SEND_KEY.Enum(), Key: &wire.KeyEvent{SpecialKey: wire.KeyEvent_ESCAPE.Enum()}}
		canceled, err := s.roundTrip(ctx, escape)
		if err != nil {
			return nil, err
		}
		if text := canceled.GetResult().GetValue(); text != "" {
			committed = append(committed, text)
		}
	}
	out, err := send(key)
	if err != nil {
		return nil, err
	}
	if s.engine.LiveConversion && (wasPreview || preedit == nil || preedit.HighlightedPosition == nil) &&
		(key.KeyCode != nil || special == wire.KeyEvent_BACKSPACE) && canPreview(out) {
		out, err = send(&wire.KeyEvent{SpecialKey: wire.KeyEvent_SPACE.Enum()})
		if err != nil {
			return nil, err
		}
		s.preview = out.GetPreedit() != nil && out.GetPreedit().HighlightedPosition != nil
	}

	if !wasPreview && navigation && sameFocus(window, out.GetCandidateWindow()) {
		s.repeatedFocus++
		if !wrap && len(out.GetCandidateWindow().GetSubCandidateWindow().GetCandidate()) != 0 {
			s.last, s.subIndex = out, 0
			return s.response(true, committed), nil
		}
	} else {
		s.repeatedFocus = 0
	}
	for step := 0; (wrap || s.repeatedFocus >= 2) && step < 20 && len(committed) == 0 &&
		sameFocus(window, out.GetCandidateWindow()); step++ {
		out, err = send(key)
		if err != nil {
			return nil, err
		}
	}
	if wrap {
		s.repeatedFocus = 0
	}
	s.last = out
	return s.response(out.GetConsumed(), committed), nil
}

func sameFocus(a, b *wire.CandidateWindow) bool {
	return a != nil && a.FocusedIndex != nil && b != nil && b.FocusedIndex != nil &&
		a.GetFocusedIndex() == b.GetFocusedIndex()
}

func atLastClause(preedit *wire.Preedit) bool {
	segments := preedit.GetSegment()
	return preedit == nil || preedit.HighlightedPosition == nil ||
		(len(segments) > 0 && segments[len(segments)-1].GetAnnotation() == wire.Preedit_Segment_HIGHLIGHT)
}

func canPreview(out *wire.Output) bool {
	preedit := out.GetPreedit()
	if !out.GetConsumed() || out.Result != nil || preedit == nil || preedit.HighlightedPosition != nil {
		return false
	}
	var reading strings.Builder
	for _, segment := range preedit.Segment {
		reading.WriteString(segment.GetValue())
	}
	text := reading.String()
	first, _ := utf8.DecodeRuneInString(text)
	if int(preedit.GetCursor()) != utf8.RuneCountInString(text) || first < 'ぁ' || first > 'ゖ' {
		return false
	}
	for _, char := range text {
		if (char >= 'ぁ' && char <= 'ゖ') || (char >= 'Ａ' && char <= 'Ｚ') ||
			(char >= 'ａ' && char <= 'ｚ') || strings.ContainsRune("ー、。，．！？!?", char) {
			continue
		}
		return false
	}
	return true
}
