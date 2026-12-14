package gerrit

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

var (
	changeIDPattern     = regexp.MustCompile(`^I[0-9a-fA-F]{40}$`)
	changeNumberPattern = regexp.MustCompile(`^\d+$`)
	// Gerrit URL patterns: /c/project/+/12345, /#/c/project/+/12345, /c/+/12345
	urlChangePatterns = []*regexp.Regexp{
		regexp.MustCompile(`/c/.+?/\+/(\d+)`),
		regexp.MustCompile(`#/c/.+?/\+/(\d+)`),
		regexp.MustCompile(`/c/\+/(\d+)`),
		regexp.MustCompile(`#/c/\+/(\d+)`),
	}
	urlPatchsetPattern = regexp.MustCompile(`/\+/(\d+)/(\d+)(?:/|$)`)
)

// IsChangeID reports whether s is a 41-character Gerrit Change-Id (I + 40 hex chars).
func IsChangeID(s string) bool {
	return changeIDPattern.MatchString(s)
}

// IsChangeNumber reports whether s is a positive numeric change number.
func IsChangeNumber(s string) bool {
	if !changeNumberPattern.MatchString(s) {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

// ExtractChangeNumber extracts a numeric change ID from a Gerrit URL, or
// returns the trimmed input unchanged if it is not a Gerrit URL.
func ExtractChangeNumber(input string) string {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	fullPath := u.Path
	if u.Fragment != "" {
		fullPath += "#" + u.Fragment
	}
	for _, re := range urlChangePatterns {
		if m := re.FindStringSubmatch(fullPath); len(m) > 1 {
			return m[1]
		}
	}
	return trimmed
}

// ParsedChangeInput represents a change reference with an optional patchset number.
type ParsedChangeInput struct {
	ChangeID string
	PatchSet int
}

// ParseChangeInput parses inputs like "12345", "12345/3", "12345:3",
// "I0123...40hex", or "https://gerrit.example.com/c/proj/+/12345/3".
func ParseChangeInput(input string) ParsedChangeInput {
	trimmed := strings.TrimSpace(input)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		id := ExtractChangeNumber(trimmed)
		if m := urlPatchsetPattern.FindStringSubmatch(trimmed); len(m) > 2 {
			if ps, err := strconv.Atoi(m[2]); err == nil && ps > 0 {
				return ParsedChangeInput{ChangeID: m[1], PatchSet: ps}
			}
		}
		return ParsedChangeInput{ChangeID: id}
	}
	// Support both 12345/3 and 12345:3, but never split Gerrit triplets (proj~branch~Change-Id)
	// and never silently truncate non-numeric suffixes (e.g. 12345/abc).
	if !strings.Contains(trimmed, "~") {
		for _, sep := range []string{"/", ":"} {
			if idx := strings.LastIndex(trimmed, sep); idx > 0 {
				left, right := trimmed[:idx], trimmed[idx+1:]
				if !strings.Contains(left, sep) {
					if ps, err := strconv.Atoi(right); err == nil && ps > 0 {
						return ParsedChangeInput{ChangeID: left, PatchSet: ps}
					}
				}
			}
		}
	}
	return ParsedChangeInput{ChangeID: trimmed}
}

// NormalizeChangeIdentifier validates and normalizes a change number,
// Change-Id, or Gerrit change URL into an identifier suitable for the REST API.
func NormalizeChangeIdentifier(value string) (string, error) {
	trimmed := ExtractChangeNumber(value)
	if IsChangeNumber(trimmed) || IsChangeID(trimmed) {
		return trimmed, nil
	}
	// Also accept Gerrit triplet form project~branch~Change-Id if explicitly provided.
	if parts := strings.Split(trimmed, "~"); len(parts) == 3 && parts[0] != "" && parts[1] != "" && IsChangeID(parts[2]) {
		return trimmed, nil
	}
	return "", apperr.New(
		apperr.KindValidation,
		`Invalid change identifier: %q. Expected a numeric change number (e.g., "12345"), a Change-Id starting with "I", or a Gerrit change URL`,
		value,
	)
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
