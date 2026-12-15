package output

import (
	"encoding/xml"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func FuzzSanitizeXMLAndCDATA(f *testing.F) {
	f.Add("hello")
	f.Add("]]>")
	f.Add("\x00\x1b[31m")
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			s = strings.ToValidUTF8(s, "")
		}
		doc := "<doc><a attr=\"" + EscapeXML(s) + "\">" + CDATA(s) + "</a></doc>"
		dec := xml.NewDecoder(strings.NewReader(doc))
		for {
			_, err := dec.Token()
			if err != nil {
				if err.Error() == "EOF" {
					return
				}
				t.Fatalf("xml decode error for doc len %d: %v", len(doc), err)
			}
		}
	})
}

func FuzzFormatCommentsXML(f *testing.F) {
	f.Add("id1", "path", "msg", "author", "tag")
	f.Add("", "/COMMIT_MSG", "]]>", "", "autogen")
	f.Fuzz(func(t *testing.T, id, path, msg, author, tag string) {
		if !utf8.ValidString(id) || !utf8.ValidString(path) || !utf8.ValidString(msg) {
			t.Skip()
		}
		tr := true
		items := []CommentWithContext{{
			Comment: gerrit.CommentInfo{
				ID: id, Path: path, Message: msg, Tag: tag,
				Line: 1, PatchSet: 2, Side: "REVISION", Updated: "2020-01-01 00:00:00",
				Unresolved: &tr, InReplyTo: "parent",
				Author: &gerrit.AccountInfo{Name: author, Email: "a@b.com", AccountID: 1},
				Range:  &gerrit.CommentRange{StartLine: 1, EndLine: 2},
			},
			Context: &gerrit.DiffContext{Before: []string{"b"}, Line: "t", After: []string{"a"}},
		}}
		out := FormatCommentsXML("fuzz-change", items)
		dec := xml.NewDecoder(strings.NewReader(out))
		for {
			_, err := dec.Token()
			if err != nil {
				if err.Error() == "EOF" {
					return
				}
				t.Fatalf("invalid comments xml: %v\n%s", err, out)
			}
		}
	})
}
