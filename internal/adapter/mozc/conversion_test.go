package mozc

import (
	"context"
	"strings"
	"testing"

	api "github.com/topazape/dojou/api/imev1"
	"github.com/topazape/dojou/internal/adapter/mozc/wire"
	"google.golang.org/protobuf/proto"
)

func namedKey(key api.NamedKey) *api.KeyEvent {
	return &api.KeyEvent{Key: &api.KeyEvent_NamedKey{NamedKey: key}}
}

func characterKey(text string) *api.KeyEvent {
	return &api.KeyEvent{Key: &api.KeyEvent_Character{Character: text}}
}

func applyKey(key *api.KeyEvent) *api.ApplyRequest {
	return &api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: key}}
}

func testPreedit(text string, converting bool) *wire.Preedit {
	segment := &wire.Preedit_Segment{
		Value: proto.String(text), ValueLength: proto.Uint32(uint32(len([]rune(text)))),
		Annotation: wire.Preedit_Segment_UNDERLINE.Enum(),
	}
	preedit := &wire.Preedit{Cursor: segment.ValueLength, Segment: []*wire.Preedit_Segment{segment}}
	if converting {
		segment.Annotation = wire.Preedit_Segment_HIGHLIGHT.Enum()
		preedit.HighlightedPosition = proto.Uint32(0)
	}
	return preedit
}

func TestConversionLivePreview(t *testing.T) {
	var keys []string
	engine := ConversionEngine{Call: func(_ context.Context, data []byte) ([]byte, error) {
		input := new(wire.Input)
		if err := proto.Unmarshal(data, input); err != nil {
			t.Fatal(err)
		}
		out := &wire.Output{Id: proto.Uint64(1), Consumed: proto.Bool(true)}
		if input.GetType() == wire.Input_SEND_KEY {
			key := input.GetKey()
			if key.KeyCode != nil {
				keys = append(keys, string(rune(key.GetKeyCode())))
				if len(keys) == 1 && (input.GetContext().PrecedingText == nil || input.GetContext().GetFollowingText() != "後") {
					t.Fatal("surrounding text presence was lost")
				}
				out.Preedit = testPreedit("かな", false)
			} else {
				keys = append(keys, key.GetSpecialKey().String())
				out.Preedit = testPreedit("仮名", key.GetSpecialKey() == wire.KeyEvent_SPACE)
			}
		}
		return proto.Marshal(out)
	}}
	ctx := context.Background()
	session, err := engine.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	request := applyKey(characterKey("a"))
	request.Surrounding = &api.SurroundingText{Before: proto.String(""), After: proto.String("後")}
	apply := func(req *api.ApplyRequest, enabled bool) *api.ApplyResponse {
		t.Helper()
		response, err := session.Apply(ctx, req, enabled)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	preview := apply(request, true)
	if preview.Display.GetPreedit().GetText() != "仮名" || preview.Display.Candidates != nil {
		t.Fatalf("unexpected preview: %v", preview)
	}
	apply(applyKey(characterKey("i")), false) // Setting is latched for the current composition.
	apply(applyKey(namedKey(api.NamedKey_KEY_SPACE)), false)
	if got := strings.Join(keys, ","); got != "a,SPACE,ESCAPE,i,SPACE" {
		t.Fatalf("engine key sequence = %s", got)
	}
}

func TestConversionSubCandidates(t *testing.T) {
	var calls []wire.SessionCommand_CommandType
	const variantID = -7
	engine := ConversionEngine{Call: func(_ context.Context, data []byte) ([]byte, error) {
		input := new(wire.Input)
		if err := proto.Unmarshal(data, input); err != nil {
			t.Fatal(err)
		}
		out := &wire.Output{Id: proto.Uint64(1), Consumed: proto.Bool(true)}
		switch input.GetType() {
		case wire.Input_SEND_KEY:
			out.Preedit = testPreedit("仮名", true)
			out.CandidateWindow = &wire.CandidateWindow{
				Size: proto.Uint32(1), Position: proto.Uint32(0), FocusedIndex: proto.Uint32(9),
				Candidate: []*wire.CandidateWindow_Candidate{{Index: proto.Uint32(9), Value: proto.String("仮名")}},
				SubCandidateWindow: &wire.CandidateWindow{
					Size: proto.Uint32(1), Position: proto.Uint32(0),
					Candidate: []*wire.CandidateWindow_Candidate{{
						Index: proto.Uint32(2), Id: proto.Int32(variantID), Value: proto.String("🤝が"),
					}},
				},
			}
		case wire.Input_SEND_COMMAND:
			command := input.GetCommand()
			calls = append(calls, command.GetType())
			if command.GetType() == wire.SessionCommand_SELECT_CANDIDATE && command.GetId() != variantID {
				t.Fatalf("wrong Mozc candidate ID: %d", command.GetId())
			}
			if command.GetType() == wire.SessionCommand_SUBMIT {
				out.Result = &wire.Result{Type: wire.Result_STRING.Enum(), Value: proto.String("🤝が")}
			}
		}
		return proto.Marshal(out)
	}}
	ctx := context.Background()
	session, err := engine.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(key api.NamedKey) *api.ApplyResponse {
		t.Helper()
		response, err := session.Apply(ctx, applyKey(namedKey(key)), false)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	parent := apply(api.NamedKey_KEY_SPACE).Display.Candidates
	if parent.GetFocusedIndex() != 0 || !parent.GetItems()[0].HasSubCandidates {
		t.Fatalf("parent panel = %v", parent)
	}
	child := apply(api.NamedKey_KEY_RIGHT).Display
	if !child.Candidates.IsSubCandidatePanel || child.Preedit.Caret != 3 ||
		child.Preedit.GetText() != "🤝が" || child.Preedit.Decorations[0].End != 3 {
		t.Fatalf("child display = %v", child)
	}
	if apply(api.NamedKey_KEY_ESCAPE).Display.Candidates.IsSubCandidatePanel {
		t.Fatal("Escape did not restore the parent panel")
	}
	apply(api.NamedKey_KEY_RIGHT)
	committed := apply(api.NamedKey_KEY_ENTER)
	if len(committed.CommittedText) != 1 || committed.CommittedText[0] != "🤝が" ||
		committed.Display.Preedit != nil || len(calls) != 2 || calls[0] != wire.SessionCommand_SELECT_CANDIDATE ||
		calls[1] != wire.SessionCommand_SUBMIT {
		t.Fatalf("confirmation: %v, commands: %v", committed, calls)
	}
}

func TestConversionKeyMapping(t *testing.T) {
	control := characterKey("n")
	control.Modifiers = []api.Modifier{api.Modifier_MODIFIER_CONTROL}
	if mapKey(control, false) != nil || mapKey(control, true).GetSpecialKey() != wire.KeyEvent_SPACE {
		t.Fatal("Ctrl-N should navigate only while converting")
	}
	control.UnmodifiedCharacter = proto.String("p")
	if mapKey(control, true).GetSpecialKey() != wire.KeyEvent_UP {
		t.Fatal("Ctrl-P should move to the previous candidate")
	}
	left := namedKey(api.NamedKey_KEY_LEFT)
	left.Modifiers = []api.Modifier{api.Modifier_MODIFIER_SHIFT}
	if key := mapKey(left, true); len(key.ModifierKeys) != 1 || key.ModifierKeys[0] != wire.KeyEvent_SHIFT ||
		key.GetSpecialKey() != wire.KeyEvent_LEFT || mapKey(left, false) != nil {
		t.Fatal("Shift-Left should resize a conversion clause")
	}
}
