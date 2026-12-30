package release

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxNotesLen is the maximum length of Manifest.Notes in characters (contract 1.10).
const MaxNotesLen = 8192

// NoteItem is one "Title | Text" line of a release note section.
type NoteItem struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// Notes is the parsed form of Manifest.Notes (contract 1.10): an optional leading
// [security] line, then [id] and [en] sections with "Title | Text" lines. Notes
// without any marker are kept verbatim as one untitled item in both languages.
type Notes struct {
	Security bool       `json:"-"`
	ID       []NoteItem `json:"id"`
	EN       []NoteItem `json:"en"`
}

// bracketMarker returns the trimmed line when it is a "[token]" line (letters only).
func bracketMarker(line string) (string, bool) {
	t := strings.TrimSpace(line)
	if len(t) < 3 || t[0] != '[' || t[len(t)-1] != ']' {
		return "", false
	}
	for i := 1; i < len(t)-1; i++ {
		c := t[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return "", false
		}
	}
	return t, true
}

// ParseNotes parses Manifest.Notes per contract 1.10. Notes without markers are returned
// verbatim; marked notes must follow the [security]/[id]/[en] layout or an error is returned.
func ParseNotes(s string) (Notes, error) {
	if len(s) > MaxNotesLen || utf8.RuneCountInString(s) > MaxNotesLen {
		return Notes{}, fmt.Errorf("release notes: longer than %d characters", MaxNotesLen)
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	first := -1
	for i, ln := range lines {
		if strings.TrimSpace(ln) != "" {
			first = i
			break
		}
	}
	if first < 0 {
		return Notes{ID: []NoteItem{}, EN: []NoteItem{}}, nil
	}
	head, marked := bracketMarker(lines[first])
	if !marked {
		for _, ln := range lines[first+1:] {
			if m, ok := bracketMarker(ln); ok {
				return Notes{}, fmt.Errorf("release notes: marker %s must be on the first line", m)
			}
		}
		item := NoteItem{Text: s}
		return Notes{ID: []NoteItem{item}, EN: []NoteItem{item}}, nil
	}
	out := Notes{Security: head == "[security]", ID: []NoteItem{}, EN: []NoteItem{}}
	cur := ""
	if !out.Security {
		if head != "[id]" && head != "[en]" {
			return Notes{}, fmt.Errorf("release notes: unknown marker %s", head)
		}
		cur = strings.Trim(head, "[]")
	}
	countID, countEN := 0, 0
	for i := first + 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if m, ok := bracketMarker(line); ok {
			switch m {
			case "[security]":
				return Notes{}, fmt.Errorf("release notes: [security] must be the first line")
			case "[id]", "[en]":
				sec := strings.Trim(m, "[]")
				if (sec == "id" && countID > 0) || (sec == "en" && countEN > 0) {
					return Notes{}, fmt.Errorf("release notes: duplicate %s section", m)
				}
				if sec == "id" && countEN > 0 {
					return Notes{}, fmt.Errorf("release notes: [id] must come before [en]")
				}
				cur = sec
			default:
				return Notes{}, fmt.Errorf("release notes: unknown marker %s", m)
			}
			continue
		}
		if cur == "" {
			return Notes{}, fmt.Errorf("release notes: expected [id] or [en] before %q", line)
		}
		title, text, ok := strings.Cut(line, "|")
		title, text = strings.TrimSpace(title), strings.TrimSpace(text)
		if !ok || title == "" || text == "" {
			return Notes{}, fmt.Errorf("release notes: line %q must be \"Title | Text\"", line)
		}
		if cur == "id" {
			out.ID = append(out.ID, NoteItem{Title: title, Text: text})
			countID++
		} else {
			out.EN = append(out.EN, NoteItem{Title: title, Text: text})
			countEN++
		}
	}
	if countID == 0 || countEN == 0 {
		return Notes{}, fmt.Errorf("release notes: needs both [id] and [en] sections with \"Title | Text\" lines")
	}
	return out, nil
}

// PrepareNotes applies cmd/release sign's -security flag and validates the notes to be signed.
func PrepareNotes(text string, security bool) (string, error) {
	if security && !hasSecurityFirstLine(text) {
		text = "[security]\n" + text
	}
	if _, err := ParseNotes(text); err != nil {
		return "", err
	}
	return text, nil
}

func hasSecurityFirstLine(s string) bool {
	for ln := range strings.SplitSeq(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t == "[security]"
		}
	}
	return false
}
