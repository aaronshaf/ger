// Package output renders ger results as styled human text, JSON, or XML.
package output

import (
	"io"
	"math"
	"os"
	"regexp"

	"golang.org/x/term"
)

const reset = "\x1b[0m"

var ansiRe = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// Styler applies ANSI colors when writing to an interactive terminal and
// NO_COLOR is not set.
type Styler struct {
	Enabled bool
}

// NewStyler constructs a Styler for w.
func NewStyler(w io.Writer) Styler {
	if os.Getenv("NO_COLOR") != "" {
		return Styler{}
	}
	return Styler{Enabled: IsTerminal(w)}
}

// IsTerminal reports whether w wraps an interactive terminal.
func IsTerminal(w io.Writer) bool {
	for w != nil {
		if f, ok := w.(interface{ Fd() uintptr }); ok {
			fd := f.Fd()
			if fd > math.MaxInt {
				return false
			}
			return term.IsTerminal(int(fd))
		}
		u, ok := w.(interface{ Unwrap() io.Writer })
		if !ok {
			return false
		}
		w = u.Unwrap()
	}
	return false
}

func (s Styler) wrap(code, text string) string {
	if !s.Enabled {
		return text
	}
	return code + text + reset
}

func (s Styler) Red(t string) string       { return s.wrap("\x1b[31m", t) }
func (s Styler) Green(t string) string     { return s.wrap("\x1b[32m", t) }
func (s Styler) Yellow(t string) string    { return s.wrap("\x1b[33m", t) }
func (s Styler) Blue(t string) string      { return s.wrap("\x1b[34m", t) }
func (s Styler) Magenta(t string) string   { return s.wrap("\x1b[35m", t) }
func (s Styler) Cyan(t string) string      { return s.wrap("\x1b[36m", t) }
func (s Styler) Gray(t string) string      { return s.wrap("\x1b[90m", t) }
func (s Styler) Bold(t string) string      { return s.wrap("\x1b[1m", t) }
func (s Styler) Dim(t string) string       { return s.wrap("\x1b[2m", t) }
func (s Styler) BoldGreen(t string) string { return s.wrap("\x1b[1;32m", t) }
func (s Styler) BoldRed(t string) string   { return s.wrap("\x1b[1;31m", t) }
func (s Styler) BoldCyan(t string) string  { return s.wrap("\x1b[1;36m", t) }
func (s Styler) BoldBlue(t string) string  { return s.wrap("\x1b[1;34m", t) }
func (s Styler) BoldYellow(t string) string {
	return s.wrap("\x1b[1;33m", t)
}

// StripANSI removes ANSI escape sequences from s.
func StripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}
