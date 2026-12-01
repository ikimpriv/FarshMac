package markdown

import (
	"html"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderUnicode(t *testing.T) {
	const mixed = "Кириллица Latin Ελληνικά العربية हिन्दी 日本語 한국어 😀"
	const paragraph = mixed + " ' \" & &amp; &quot; &apos; &#38; & " + mixed
	const renderedParagraph = mixed + " ' \" & & \" ' & & " + mixed

	const heading = "# Heading\n\n"
	const middle = "Середина · μέση · وسط · 中間 🧭"
	const tail = "Конец · τέλος · نهاية · 終わり 🏁"
	const listItem = "Пункт · στοιχείο · 項目 📌"
	const codeLine = "код <&> 程式 💻"
	const suffix = "- " + listItem + "\n\n" + "```text\n" + codeLine + "\n```\n\n" + tail + "\n"

	repeats := (Limit - len(heading+middle+"\n\n"+suffix)) / (2 * len(paragraph+"\n\n"))
	half := strings.Repeat(paragraph+"\n\n", repeats)
	long := heading + half + middle + "\n\n" + half + suffix
	extra := strings.Repeat("x", Limit-len(long))
	long = strings.TrimSuffix(long, "\n") + extra + "\n"

	const headingHTML = "<h1 id=\"md-content-heading\">Heading</h1>\n"
	wrapParagraph := func(line string) string {
		return "<p>" + html.EscapeString(line) + "</p>\n"
	}
	halfHTML := strings.Repeat(wrapParagraph(renderedParagraph), repeats)
	suffixHTML := "<ul>\n<li>" + listItem + "</li>\n</ul>\n" +
		"<pre><code>" + html.EscapeString(codeLine) + "\n</code></pre>\n" +
		wrapParagraph(tail+extra)

	for _, tc := range []struct {
		name   string
		source string
		want   string
	}{
		{"short", mixed + "\n", wrapParagraph(mixed)},
		{"limit", long, headingHTML + halfHTML + wrapParagraph(middle) + halfHTML + suffixHTML},
		{"ascii", heading + "Plain ASCII & punctuation.\n", headingHTML + wrapParagraph("Plain ASCII & punctuation.")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := Render(tc.source)
			gotLines := strings.Split(out, "\n")
			wantLines := strings.Split(tc.want, "\n")
			for i, want := range wantLines {
				if i >= len(gotLines) {
					t.Fatalf("missing HTML line %d of %d", i+1, len(wantLines))
				}
				if got := gotLines[i]; got != want {
					t.Fatalf("HTML line %d differs (valid UTF-8: %t):\n got %.400q\nwant %.400q", i+1, utf8.ValidString(out), got, want)
				}
			}
			if len(gotLines) != len(wantLines) {
				t.Fatalf("got %d HTML lines, want %d", len(gotLines), len(wantLines))
			}
		})
	}
}

func TestRenderTruncationAtRuneBoundary(t *testing.T) {
	prefix := strings.Repeat("a", Limit-len("界")-2) + "界"
	out := Render(prefix + "😀tail")
	nearLimit := out[min(len(out), len(prefix)-12):]
	if !utf8.ValidString(out) || strings.ContainsRune(out, utf8.RuneError) {
		t.Errorf("preview contains a partial rune or replacement character near the limit: %.80q", nearLimit)
	}
	if !strings.HasPrefix(out, "<p>"+prefix+"</p>\n") || !strings.Contains(out, "Preview limited to 256 KiB.") {
		t.Errorf("preview did not preserve complete runes and the limit notice near the limit: %.100q", nearLimit)
	}
}
