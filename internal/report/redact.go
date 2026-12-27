package report

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/people"
)

// The planted value is synthetic and is the proof, so it is shown. The text around it
// belongs to the app and may hold real keys or personal data, so anything there that looks
// like one is masked. This is a filter, not a guarantee: plain words stay readable.

const mask = "[masked]"

var (
	// The value after a name that promises a secret, even when it is an ordinary word.
	secretValue = regexp.MustCompile(`(?i)([a-z_-]*(?:api[_-]?key|token|secret|passw(?:or)?d|pwd|auth[a-z]*|bearer|session|cookie|signature|credential)[a-z_-]*["']?\s*[:=\s]\s*["']?(?:bearer |basic )?)([^\s"'&,;<>{}]+)`)
	// Numbers written in groups: phones, cards, insurance numbers.
	groupedDigits = regexp.MustCompile(`\d(?:[ ().-]{0,2}\d){4,}`)
	// Words of 4 or more characters with a digit or an @: IDs, keys, email addresses.
	word = regexp.MustCompile(`[\pL\pN._%+@=~$!*#-]{4,}`)
	// A cut-off piece at the end of the excerpt can be shorter.
	cutStart = regexp.MustCompile(`^[\pL\pN]*\pN[\pL\pN]*`)
	cutEnd   = regexp.MustCompile(`[\pL\pN]*\pN[\pL\pN]*$`)
)

func maskText(s string) string {
	s = secretValue.ReplaceAllString(s, "${1}"+mask)
	s = groupedDigits.ReplaceAllString(s, mask)
	return word.ReplaceAllStringFunc(s, func(w string) string {
		if strings.ContainsFunc(w, func(r rune) bool { return r == '@' || unicode.IsDigit(r) }) {
			return mask
		}
		return w
	})
}

type piece struct {
	Text  string
	Match bool
}

// redact splits an excerpt into the planted value and the masked text around it.
func redact(excerpt string, f model.Finding) []piece {
	start, end := findValue(excerpt, f)
	if start == end {
		return []piece{{Text: "The value does not appear in one piece here, so the text is not shown."}}
	}
	var out []piece
	if start > 0 {
		out = append(out, piece{Text: visible(cutStart.ReplaceAllString(maskText(excerpt[:start]), mask))})
	}
	out = append(out, piece{visible(excerpt[start:end]), true})
	if end < len(excerpt) {
		out = append(out, piece{Text: visible(cutEnd.ReplaceAllString(maskText(excerpt[end:]), mask))})
	}
	return out
}

// findValue returns where the planted value is, in any of its normal spellings. For a value
// split across requests it returns the longest part of at least 3 bytes.
func findValue(text string, f model.Finding) (start, end int) {
	forms := people.Forms(people.Field(f.Field), f.Marker.Value)
	for _, form := range forms {
		if i := strings.Index(text, form); i >= 0 && form != "" {
			return i, i + len(form)
		}
	}
	if len(f.Evidence.JoinedWith) == 0 {
		return 0, 0
	}
	const shortest = 3
	for _, form := range forms {
		for i := range form {
			for j := len(form); j-i >= max(shortest, end-start+1); j-- {
				if k := strings.Index(text, form[i:j]); k >= 0 {
					start, end = k, k+j-i
					break
				}
			}
		}
	}
	return start, end
}

// maskPath hides path segments that look like secrets or customer IDs, as in
// /hooks/T024BE7LD/8kXqPz. Version numbers and the planted value stay.
func maskPath(path string, f model.Finding) string {
	const longest = 200
	segments := strings.Split(path, "/")
	for i, s := range segments {
		if start, end := findValue(s, f); start == end {
			segments[i] = maskText(s)
		}
	}
	path = strings.Join(segments, "/")
	if r := []rune(path); len(r) > longest {
		path = string(r[:longest]) + "..."
	}
	return path
}

// visible replaces characters that are invisible or reorder text. Left alone, they would let
// captured traffic change how a line of evidence reads.
func visible(s string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "\uFFFD") {
		if r != ' ' && (unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) || r == '\u115F' || r == '\u3164') {
			_, _ = fmt.Fprintf(&b, "<U+%04X>", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
