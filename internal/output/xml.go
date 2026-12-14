package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// XMLHeader is the standard XML declaration emitted by --xml commands.
const XMLHeader = `<?xml version="1.0" encoding="UTF-8"?>`

var xmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

// SanitizeXML removes XML 1.0 illegal control characters, ANSI escapes, and
// invalid UTF-8 sequences.
func SanitizeXML(s string) string {
	s = StripANSI(s)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return r
		case r < 0x20 || r == 0x7f || r == 0xFFFE || r == 0xFFFF:
			return -1
		}
		return r
	}, s)
}

// EscapeXML escapes special XML characters after sanitizing illegal characters.
func EscapeXML(s string) string {
	return xmlEscaper.Replace(SanitizeXML(s))
}

// CDATA wraps s in a CDATA section, safely splitting any "]]>" sequences.
func CDATA(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(SanitizeXML(s), "]]>", "]]]]><![CDATA[>") + "]]>"
}

// JSON marshals v with 2-space indentation without HTML escaping.
func JSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf(`{"status":"error","error":%q}`, err.Error())
	}
	return strings.TrimRight(buf.String(), "\n")
}

// ErrorJSON formats a structured JSON error payload.
func ErrorJSON(message string) string {
	return JSON(map[string]string{
		"status": "error",
		"error":  message,
	})
}

// ErrorXML formats a structured XML error payload wrapped in rootTag.
func ErrorXML(rootTag, message string) string {
	return strings.Join([]string{
		XMLHeader,
		"<" + rootTag + ">",
		"  <status>error</status>",
		"  <error>" + CDATA(message) + "</error>",
		"</" + rootTag + ">",
	}, "\n")
}
