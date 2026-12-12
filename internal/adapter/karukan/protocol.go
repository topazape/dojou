package karukan

import (
	"unicode/utf8"

	api "github.com/dojou-dev/dojou/api/imev1"
	"google.golang.org/protobuf/proto"
)

// Values on the wire are XKB keysyms.
var namedKeys = map[api.NamedKey]uint32{
	api.NamedKey_KEY_SPACE:     0x20,
	api.NamedKey_KEY_ENTER:     0xff0d,
	api.NamedKey_KEY_ESCAPE:    0xff1b,
	api.NamedKey_KEY_TAB:       0xff09,
	api.NamedKey_KEY_BACKSPACE: 0xff08,
	api.NamedKey_KEY_DELETE:    0xffff,
	api.NamedKey_KEY_LEFT:      0xff51,
	api.NamedKey_KEY_RIGHT:     0xff53,
	api.NamedKey_KEY_UP:        0xff52,
	api.NamedKey_KEY_DOWN:      0xff54,
	api.NamedKey_KEY_HOME:      0xff50,
	api.NamedKey_KEY_END:       0xff57,
	api.NamedKey_KEY_PAGE_UP:   0xff55,
	api.NamedKey_KEY_PAGE_DOWN: 0xff56,
	api.NamedKey_KEY_F6:        0xffc3,
	api.NamedKey_KEY_F7:        0xffc4,
	api.NamedKey_KEY_F8:        0xffc5,
	api.NamedKey_KEY_F9:        0xffc6,
	api.NamedKey_KEY_F10:       0xffc7,
	api.NamedKey_KEY_KANA:      0xffec, // Karukan maps the JIS Kana key to Super_R.
	api.NamedKey_KEY_EISU:      0xff30,
}

type processKey struct {
	Keysym    uint32          `json:"keysym"`
	Release   bool            `json:"is_release"`
	Modifiers map[string]bool `json:"modifiers,omitempty"`
}

func mapKey(input *api.KeyEvent) (processKey, bool) {
	key := processKey{Keysym: namedKeys[input.GetNamedKey()], Release: input.GetRelease()}
	character := input.GetCharacter()
	for _, mod := range input.GetModifiers() {
		if key.Modifiers == nil {
			key.Modifiers = make(map[string]bool)
		}
		switch mod {
		case api.Modifier_MODIFIER_CONTROL:
			key.Modifiers["control"] = true
			if character != "" && input.UnmodifiedCharacter != nil {
				character = *input.UnmodifiedCharacter
			}
		case api.Modifier_MODIFIER_SHIFT:
			key.Modifiers["shift"] = true
		case api.Modifier_MODIFIER_ALT:
			key.Modifiers["alt"] = true
		case api.Modifier_MODIFIER_SUPER:
			key.Modifiers["super"] = true
		default:
			return key, false
		}
	}
	if character != "" {
		r, n := utf8.DecodeRuneInString(character)
		if n != len(character) || r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return key, false
		}
		key.Keysym = uint32(r)
		if r > 0xff {
			key.Keysym |= 0x01000000
		}
	}
	return key, key.Keysym != 0
}

type action struct {
	Type       string
	Text       string
	Caret      uint32
	Attributes []struct {
		Start, End uint32
		Style      string
	}
	Candidates []struct {
		Text        string
		Description *string
	}
	Cursor     uint32
	Page       uint32
	TotalPages uint32 `json:"total_pages"`
}

var decorations = map[string]api.Decoration{
	"underline":        api.Decoration_DECORATION_UNDERLINE,
	"underline_double": api.Decoration_DECORATION_DOUBLE_UNDERLINE,
	"highlight":        api.Decoration_DECORATION_HIGHLIGHT,
	"reverse":          api.Decoration_DECORATION_REVERSE,
}

func (a *action) preedit() *api.Preedit {
	if a.Text == "" {
		return nil
	}
	p := &api.Preedit{Text: a.Text, Caret: a.Caret}
	for _, attr := range a.Attributes {
		p.Decorations = append(p.Decorations, &api.Span{Start: attr.Start, End: attr.End, Decoration: decorations[attr.Style]})
	}
	return p
}

func (a *action) panel() *api.CandidatePanel {
	if len(a.Candidates) == 0 {
		return nil
	}
	panel := &api.CandidatePanel{Page: proto.Uint32(a.Page), TotalPages: proto.Uint32(a.TotalPages)}
	if uint64(a.Cursor) < uint64(len(a.Candidates)) {
		panel.FocusedIndex = proto.Uint32(a.Cursor)
	}
	for i, candidate := range a.Candidates {
		panel.Items = append(panel.Items, &api.Candidate{Id: uint32(i), Text: candidate.Text, Description: candidate.Description})
	}
	return panel
}
