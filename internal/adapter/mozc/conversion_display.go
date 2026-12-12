package mozc

import (
	"strings"
	"unicode/utf8"

	api "github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/internal/adapter/mozc/wire"
	"google.golang.org/protobuf/proto"
)

var specialKeys = map[api.NamedKey]wire.KeyEvent_SpecialKey{
	api.NamedKey_KEY_SPACE:     wire.KeyEvent_SPACE,
	api.NamedKey_KEY_ENTER:     wire.KeyEvent_ENTER,
	api.NamedKey_KEY_ESCAPE:    wire.KeyEvent_ESCAPE,
	api.NamedKey_KEY_TAB:       wire.KeyEvent_TAB,
	api.NamedKey_KEY_BACKSPACE: wire.KeyEvent_BACKSPACE,
	api.NamedKey_KEY_DELETE:    wire.KeyEvent_DEL,
	api.NamedKey_KEY_LEFT:      wire.KeyEvent_LEFT,
	api.NamedKey_KEY_RIGHT:     wire.KeyEvent_RIGHT,
	api.NamedKey_KEY_UP:        wire.KeyEvent_UP,
	api.NamedKey_KEY_DOWN:      wire.KeyEvent_DOWN,
	api.NamedKey_KEY_HOME:      wire.KeyEvent_HOME,
	api.NamedKey_KEY_END:       wire.KeyEvent_END,
	api.NamedKey_KEY_PAGE_UP:   wire.KeyEvent_PAGE_UP,
	api.NamedKey_KEY_PAGE_DOWN: wire.KeyEvent_PAGE_DOWN,
	api.NamedKey_KEY_F6:        wire.KeyEvent_F6,
	api.NamedKey_KEY_F7:        wire.KeyEvent_F7,
	api.NamedKey_KEY_F8:        wire.KeyEvent_F8,
	api.NamedKey_KEY_F9:        wire.KeyEvent_F9,
	api.NamedKey_KEY_F10:       wire.KeyEvent_F10,
	api.NamedKey_KEY_KANA:      wire.KeyEvent_KANA,
	api.NamedKey_KEY_EISU:      wire.KeyEvent_EISU,
}

func mapKey(input *api.KeyEvent, converting bool) *wire.KeyEvent {
	if input.GetRelease() {
		return nil
	}
	shift, control := false, false
	for _, modifier := range input.GetModifiers() {
		switch modifier {
		case api.Modifier_MODIFIER_SHIFT:
			shift = true
		case api.Modifier_MODIFIER_CONTROL:
			control = true
		case api.Modifier_MODIFIER_SUPER, api.Modifier_MODIFIER_ALT:
			return nil
		}
	}
	if control {
		if !converting || shift {
			return nil
		}
		// Space and Up navigate consistently across Mozc's default keymaps.
		character := input.GetUnmodifiedCharacter()
		if input.UnmodifiedCharacter == nil {
			character = input.GetCharacter()
		}
		switch strings.ToLower(character) {
		case "n":
			return &wire.KeyEvent{SpecialKey: wire.KeyEvent_SPACE.Enum()}
		case "p":
			return &wire.KeyEvent{SpecialKey: wire.KeyEvent_UP.Enum()}
		default:
			return nil
		}
	}
	if special, ok := specialKeys[input.GetNamedKey()]; ok {
		key := &wire.KeyEvent{SpecialKey: special.Enum()}
		if shift && (special == wire.KeyEvent_LEFT || special == wire.KeyEvent_RIGHT) {
			if !converting {
				return nil
			}
			key.ModifierKeys = []wire.KeyEvent_ModifierKey{wire.KeyEvent_SHIFT}
		}
		return key
	}
	text := input.GetCharacter()
	if text == "" {
		return nil
	}
	char, size := utf8.DecodeRuneInString(text)
	if size == len(text) && char < utf8.RuneSelf {
		return &wire.KeyEvent{KeyCode: proto.Uint32(uint32(char))}
	}
	return &wire.KeyEvent{KeyString: proto.String(text)}
}

func (s *conversionSession) response(consumed bool, committed []string) *api.ApplyResponse {
	response := &api.ApplyResponse{Consumed: consumed, Display: &api.DisplayState{}}
	for _, text := range committed {
		if text != "" {
			response.CommittedText = append(response.CommittedText, text)
		}
	}
	response.Display.Candidates, _ = s.candidatePanel()
	source := s.last.GetPreedit()
	if len(source.GetSegment()) == 0 {
		return response
	}
	var text strings.Builder
	var end uint32
	preedit := &api.Preedit{}
	converting := source.HighlightedPosition != nil
	for i, segment := range source.GetSegment() {
		value := segment.GetValue()
		decoration := api.Decoration_DECORATION_UNDERLINE
		if segment.GetAnnotation() == wire.Preedit_Segment_HIGHLIGHT {
			decoration = api.Decoration_DECORATION_HIGHLIGHT
			if converting {
				preedit.FocusedClause = proto.Uint32(uint32(i))
			}
			if s.subIndex >= 0 {
				value = s.last.GetCandidateWindow().GetSubCandidateWindow().GetCandidate()[s.subIndex].GetValue()
			}
		}
		start := end
		end += uint32(utf8.RuneCountInString(value))
		text.WriteString(value)
		preedit.Decorations = append(preedit.Decorations, &api.Span{Start: start, End: end, Decoration: decoration})
		if converting {
			preedit.Clauses = append(preedit.Clauses, &api.Span{Start: start, End: end})
		}
	}
	preedit.Text = text.String()
	preedit.Caret = min(source.GetCursor(), end)
	if s.subIndex >= 0 {
		preedit.Caret = end
	}
	response.Display.Preedit = preedit
	return response
}

func (s *conversionSession) candidatePanel() (*api.CandidatePanel, []*wire.CandidateWindow_Candidate) {
	window := s.last.GetCandidateWindow()
	panel := &api.CandidatePanel{}
	if s.subIndex >= 0 {
		window = window.GetSubCandidateWindow()
		panel.IsSubCandidatePanel = true
	} else if s.engine.LiveConversion && (s.preview || window == nil || window.FocusedIndex == nil) {
		return nil, nil
	}
	candidates := window.GetCandidate()
	if len(candidates) == 0 {
		return nil, nil
	}
	for i, candidate := range candidates {
		item := &api.Candidate{Id: candidate.GetIndex(), Text: candidate.GetValue()}
		if annotation := candidate.GetAnnotation(); annotation != nil {
			item.Description, item.Shortcut = annotation.Description, annotation.Shortcut
			description := annotation.GetDescription()
			item.IsPictograph = strings.HasPrefix(description, "絵文字") || strings.HasPrefix(description, "顔文字")
		}
		if i == s.subIndex || (s.subIndex < 0 && window.FocusedIndex != nil && candidate.GetIndex() == window.GetFocusedIndex()) {
			panel.FocusedIndex = proto.Uint32(uint32(i))
			item.HasSubCandidates = s.subIndex < 0 && len(window.GetSubCandidateWindow().GetCandidate()) > 0
		}
		panel.Items = append(panel.Items, item)
	}
	return panel, candidates
}
