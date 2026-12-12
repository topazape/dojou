package mozc

import (
	"context"
	"errors"
	"slices"
	"testing"

	api "github.com/dojou-dev/dojou/api/settingsv1"
	"github.com/dojou-dev/dojou/internal/adapter/mozc/wire"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestSettingsPreserveSharedConfig(t *testing.T) {
	original := &wire.Config{CustomRomanTable: []byte("custom"), PresentationMode: proto.Bool(true)}
	original.ProtoReflect().SetUnknown([]byte{0xc0, 0x3e, 0x01})
	stored := proto.CloneOf(original)
	writes := 0
	s := settingsServer{call: func(_ context.Context, data []byte) ([]byte, error) {
		var req wire.Input
		if err := proto.Unmarshal(data, &req); err != nil {
			return nil, err
		}
		out := &wire.Output{Id: proto.Uint64(0)}
		switch req.GetType() {
		case wire.Input_GET_CONFIG:
			out.Config = stored
		case wire.Input_SET_CONFIG:
			stored = req.Config
			writes++
		default:
			t.Fatalf("unexpected command: %v", req.GetType())
		}
		return proto.Marshal(out)
	}}
	current, err := s.Get(t.Context(), &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	prefs := current.GetPreferences()
	if !current.CanClearHistory || prefs.DisableLearning == nil || prefs.HistoryMode == nil || prefs.TypingCorrection == nil || prefs.MaximumCandidates == nil || prefs.GetMaximumCandidates() != 3 {
		t.Fatalf("missing defaults: %v", current)
	}
	changes := &api.Preferences{
		DisableLearning: proto.Bool(true), TypingCorrection: proto.Bool(true),
		HistoryMode: api.HistoryMode_HISTORY_MODE_READ_ONLY.Enum(), MaximumCandidates: proto.Uint32(7),
	}
	updated, err := s.Update(t.Context(), changes)
	if err != nil || !proto.Equal(updated.GetPreferences(), changes) {
		t.Fatalf("update: %v, %v", updated, err)
	}
	// An external client changed another field between edits.
	stored.CustomRomanTable = []byte("external edit")
	updated, err = s.Update(t.Context(), &api.Preferences{DisableLearning: proto.Bool(false)})
	if err != nil {
		t.Fatal(err)
	}
	want := proto.CloneOf(original)
	want.CustomRomanTable = []byte("external edit")
	want.IncognitoMode, want.UseTypingCorrection = proto.Bool(false), proto.Bool(true)
	want.HistoryLearningLevel, want.SuggestionsSize = wire.Config_READ_ONLY.Enum(), proto.Uint32(7)
	if updated.GetPreferences().GetDisableLearning() || !proto.Equal(stored, want) {
		t.Fatalf("partial update replaced other settings: %v", stored)
	}
	for _, invalid := range []*api.Preferences{{MaximumCandidates: proto.Uint32(0)}, {MaximumCandidates: proto.Uint32(10)}, {HistoryMode: api.HistoryMode(10).Enum()}} {
		if _, err := s.Update(t.Context(), invalid); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid preferences: %v", err)
		}
	}
	if _, err := s.Update(t.Context(), &api.Preferences{}); err != nil {
		t.Fatal(err)
	}
	unknown := &api.Preferences{}
	unknown.ProtoReflect().SetUnknown([]byte{0x28, 1})
	if _, err := s.Update(t.Context(), unknown); status.Code(err) != codes.Unimplemented {
		t.Fatalf("unknown preference: %v", err)
	}
	if writes != 2 {
		t.Fatalf("unexpected SET_CONFIG count: %d", writes)
	}
}

func TestClearBothHistories(t *testing.T) {
	for _, failPrediction := range []bool{false, true} {
		var calls []wire.Input_CommandType
		s := settingsServer{call: func(_ context.Context, data []byte) ([]byte, error) {
			var req wire.Input
			if err := proto.Unmarshal(data, &req); err != nil {
				return nil, err
			}
			if req.Id != nil {
				t.Fatal("history command used an input session")
			}
			calls = append(calls, req.GetType())
			if failPrediction && req.GetType() == wire.Input_CLEAR_USER_PREDICTION {
				return nil, errors.New("prediction store unavailable")
			}
			return proto.Marshal(&wire.Output{Id: proto.Uint64(0)})
		}}
		_, err := s.ClearHistory(t.Context(), &emptypb.Empty{})
		if (err != nil) != failPrediction || !slices.Equal(calls, []wire.Input_CommandType{wire.Input_CLEAR_USER_HISTORY, wire.Input_CLEAR_USER_PREDICTION}) {
			t.Fatalf("clear: calls %v, error %v", calls, err)
		}
	}
}
