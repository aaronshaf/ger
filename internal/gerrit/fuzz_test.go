package gerrit

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func FuzzParseChangeInput(f *testing.F) {
	f.Add("12345")
	f.Add("12345/3")
	f.Add("https://gerrit.example.com/c/proj/+/99/2")
	f.Add("")
	f.Add("not-a-url/with/slashes")
	f.Add("I0123456789abcdef0123456789abcdef01234567/5")
	f.Fuzz(func(t *testing.T, in string) {
		if !utf8.ValidString(in) {
			t.Skip()
		}
		p := ParseChangeInput(in)
		if p.PatchSet < 0 {
			t.Errorf("PatchSet %d < 0 for input %q", p.PatchSet, in)
		}
	})
}

func FuzzNormalizeChangeIdentifier(f *testing.F) {
	valid := "I0123456789abcdef0123456789abcdef01234567"
	f.Add("12345")
	f.Add(valid)
	f.Add("  12345  ")
	f.Add("https://gerrit.example.com/c/p/+/42")
	f.Add("")
	f.Add("bad")
	f.Fuzz(func(t *testing.T, in string) {
		if !utf8.ValidString(in) {
			t.Skip()
		}
		out, err := NormalizeChangeIdentifier(in)
		if err == nil {
			if strings.TrimSpace(out) == "" {
				t.Error("success but empty trimmed output")
			}
			if out != strings.TrimSpace(out) {
				t.Errorf("output not trimmed: %q", out)
			}
		}
	})
}

func FuzzBuildCommentThreads(f *testing.F) {
	f.Add(uint8(0), "a", "b", "")
	f.Add(uint8(1), "id1", "id2", "id1")
	f.Add(uint8(2), "x", "y", "z")
	f.Add(uint8(3), "loop", "loop", "loop")
	f.Fuzz(func(t *testing.T, seed uint8, idA, idB, replyTo string) {
		if !utf8.ValidString(idA) || !utf8.ValidString(idB) || !utf8.ValidString(replyTo) {
			t.Skip()
		}
		ids := []string{idA, idB}
		for i := range ids {
			if ids[i] == "" {
				ids[i] = strconv.Itoa(i)
			}
		}
		n := int(seed%8) + 1
		var comments []CommentInfo
		for i := 0; i < n; i++ {
			id := ids[i%len(ids)] + strconv.Itoa(i)
			c := CommentInfo{
				ID:      id,
				Path:    "f.go",
				Message: "m",
				Updated: strings.Repeat("0", 20-len(strconv.Itoa(i))) + strconv.Itoa(i),
			}
			switch (seed + uint8(i)) % 5 {
			case 0:
				// root
			case 1:
				c.InReplyTo = ids[(i+1)%len(ids)] + strconv.Itoa((i+1)%n)
			case 2:
				c.InReplyTo = id // self-loop
			case 3:
				if i > 0 {
					c.InReplyTo = comments[i-1].ID
				}
			case 4:
				c.InReplyTo = replyTo
			}
			comments = append(comments, c)
		}

		done := make(chan []CommentThread, 1)
		go func() {
			done <- BuildCommentThreads(comments)
		}()
		var threads []CommentThread
		select {
		case threads = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("BuildCommentThreads did not terminate (possible infinite loop)")
		}
		total := 0
		for _, th := range threads {
			total += len(th.Comments)
		}
		if total != len(comments) {
			t.Errorf("thread comment count %d != input %d", total, len(comments))
		}
	})
}

var hunkHeaderRe = regexp.MustCompile(`@@ -(\d+),(\d+) \+(\d+),(\d+) @@`)

func FuzzConvertToUnifiedDiff(f *testing.F) {
	f.Add([]byte("a"), []byte("b"), true, false)
	f.Add([]byte(""), []byte(""), false, false)
	f.Add([]byte("only-old"), []byte(""), false, true)
	f.Fuzz(func(t *testing.T, aBytes, bBytes []byte, binary, skip bool) {
		sec := DiffContentSection{}
		for _, line := range strings.Split(string(aBytes), "\n") {
			if line != "" || len(aBytes) == 0 {
				sec.A = append(sec.A, line)
			}
		}
		for _, line := range strings.Split(string(bBytes), "\n") {
			if line != "" || len(bBytes) == 0 {
				sec.B = append(sec.B, line)
			}
		}
		content := []DiffContentSection{{AB: []string{"ctx1", "ctx2"}}}
		if len(sec.A) > 0 || len(sec.B) > 0 {
			content = append(content, sec)
		}
		if skip {
			content = append(content, DiffContentSection{Skip: 3})
			content = append(content, DiffContentSection{AB: []string{"after"}})
		}
		diff := &FileDiffContent{Content: content, Binary: binary}
		out := ConvertToUnifiedDiff(diff, "fuzz.go")
		_ = out
		if binary || skip {
			return
		}
		for _, line := range strings.Split(out, "\n") {
			m := hunkHeaderRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			oldCount, _ := strconv.Atoi(m[2])
			newCount, _ := strconv.Atoi(m[4])
			// Count lines in following hunk until next @@ or end
			var oldCtx, oldDel, newCtx, newAdd int
			rest := strings.SplitN(out, line+"\n", 2)
			if len(rest) < 2 {
				continue
			}
			for _, hl := range strings.Split(rest[1], "\n") {
				if strings.HasPrefix(hl, "@@ ") {
					break
				}
				if strings.HasPrefix(hl, "diff --git") || strings.HasPrefix(hl, "---") || strings.HasPrefix(hl, "+++") {
					continue
				}
				if len(hl) == 0 {
					continue
				}
				switch hl[0] {
				case ' ':
					oldCtx++
					newCtx++
				case '-':
					oldDel++
				case '+':
					newAdd++
				}
			}
			wantOld := oldCtx + oldDel
			wantNew := newCtx + newAdd
			if wantOld != oldCount {
				t.Errorf("hunk old count header %d != lines %d (ctx+del)", oldCount, wantOld)
			}
			if wantNew != newCount {
				t.Errorf("hunk new count header %d != lines %d (ctx+add)", newCount, wantNew)
			}
		}
	})
}
