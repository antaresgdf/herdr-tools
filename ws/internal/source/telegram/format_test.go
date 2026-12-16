package telegram

import (
	"encoding/xml"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// Decode each part separately so a later part cannot repair broken tags or entities.
func visible(t *testing.T, parts []string) string {
	t.Helper()
	var text strings.Builder
	for i, part := range parts {
		d := xml.NewDecoder(strings.NewReader(part))
		start := text.Len()
		for {
			token, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("part %d: %v", i, err)
			}
			if data, ok := token.(xml.CharData); ok {
				text.Write(data)
			}
		}
		if n := utf8.RuneCountInString(text.String()[start:]); n == 0 || n > 4096 {
			t.Fatalf("part %d: %d visible characters", i, n)
		}
	}
	return text.String()
}

func TestFormatLimits(t *testing.T) {
	for _, r := range []string{"a", "я", "💡", "&", "<"} {
		for _, tc := range []struct{ size, parts int }{{4095, 1}, {4096, 1}, {4097, 2}} {
			t.Run(fmt.Sprintf("%s/%d", r, tc.size), func(t *testing.T) {
				raw := strings.Repeat(r, tc.size)
				got := Format("**" + raw + "**")
				if len(got) != tc.parts || visible(t, got) != raw {
					t.Fatalf("got %d parts, want %d with original text", len(got), tc.parts)
				}
				for _, part := range got {
					if !strings.HasPrefix(part, "<b>") || !strings.HasSuffix(part, "</b>") {
						t.Error("missing bold tag")
					}
				}
			})
		}
	}
}

func TestFormatBreaks(t *testing.T) {
	for _, tc := range []struct{ prefix, rest string }{
		{"A\n\nБ\n\n", "a\nb c"},
		{"a\nb\n", "c d"},
		{"a b ", "cd"},
		{strings.Repeat("🙂", 4096), ""},
	} {
		s := tc.prefix + tc.rest + strings.Repeat("界", 4096)
		if got := Format(s); got[0] != tc.prefix || visible(t, got) != s {
			t.Errorf("bad break for %q", tc.rest)
		}
	}
}

func TestFormatSkipsBlankParts(t *testing.T) {
	full := strings.Repeat("я", 4096)
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{full + "\n", []string{full}},
		{full + strings.Repeat(" ", 4096) + "x", []string{full, "x"}},
		{" \n\t ", nil},
		{"```\n \t\n```", nil},
		{" x ", []string{" x "}},
	} {
		if got := Format(tc.input); !slices.Equal(got, tc.want) {
			t.Errorf("%d bytes: got %d parts, want %d", len(tc.input), len(got), len(tc.want))
		}
	}
}

func TestFormatMarkdown(t *testing.T) {
	if got := Format(""); len(got) != 0 {
		t.Fatal(got)
	}
	for _, tc := range []struct{ in, want string }{
		{"<b> &amp; \"'", "&lt;b&gt; &amp;amp; &#34;&#39;"},
		{"**a** __б__ *c* _d_", "<b>a</b> <b>б</b> <i>c</i> <i>d</i>"},
		{"***x***", "<b><i>x</i></b>"},
		{"**a `*b* &` c**", "<b>a </b><code>*b* &amp;</code><b> c</b>"},
		{"**[_go_](https://x.test/?a=\"1\"&b=2)**", `<b><a href="https://x.test/?a=&#34;1&#34;&amp;b=2"><i>go</i></a></b>`},
		{"# item_name_id 2 * 3 * 4", "# item_name_id 2 * 3 * 4"},
		{"build_12_34.zip https://e.co/file_1_backup", "build_12_34.zip https://e.co/file_1_backup"},
		{"https://example.test/_prod_/report", "https://example.test/_prod_/report"},
		{"restore app/*/src/*", "restore app/*/src/*"},
		{"import __init__.py", "import __init__.py"},
		{"__init__.py and __bold__. See _this_.", "__init__.py and <b>bold</b>. See <i>this</i>."},
		{"**/tmp/file** and **/tmp/**", "<b>/tmp/file</b> and <b>/tmp/</b>"},
		{"[`CI 87`](https://ci.co/87)", `<a href="https://ci.co/87">CI 87</a>`},
		{"![alt](https://e.co) [x](file:a) **loose `", "![alt](https://e.co) [x](file:a) **loose `"},
		{"hi\n```\n**<&\n`x`\n```\nbye", "hi\n<pre>**&lt;&amp;\n`x`</pre>\nbye"},
		{"```go\n**unterminated** <&", `<pre><code class="language-go">**unterminated** &lt;&amp;</code></pre>`},
	} {
		if got := Format(tc.in); !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatReopensTags(t *testing.T) {
	line := strings.Repeat("ю<&💡", 2300)
	for _, tc := range []struct{ md, open, close string }{
		{"```go\n" + line + "\n```", `<pre><code class="language-go">`, "</code></pre>"},
		{"`" + line + "`", "<code>", "</code>"},
		{"[**_" + line + "_**](https://e.co)", `<a href="https://e.co"><b><i>`, "</i></b></a>"},
	} {
		parts := Format(tc.md)
		if len(parts) != 3 || visible(t, parts) != line {
			t.Fatalf("%s: text changed or wrong part count", tc.open)
		}
		for _, p := range parts {
			if !strings.HasPrefix(p, tc.open) || !strings.HasSuffix(p, tc.close) {
				t.Errorf("lost %s or %s", tc.open, tc.close)
			}
		}
	}
}

func TestFormatPreservesText(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 17))
	chars := []rune("abcБЫ字🐾🍀<&>\"'!+=42")
	for trial := range 100 {
		var markdown, want strings.Builder
		for range 1 + rng.IntN(100) {
			raw := make([]rune, 1+rng.IntN(320))
			for i := range raw {
				raw[i] = chars[rng.IntN(len(chars))]
			}
			s := string(raw)
			switch rng.IntN(6) {
			case 0:
				markdown.WriteString("**_" + s + "_**")
			case 1:
				markdown.WriteString("[" + s + "](https://e.co?a=1&b=2)")
			case 2:
				s = "**" + s + "**"
				markdown.WriteString("`" + s + "`")
			case 3:
				markdown.WriteString("\n```go\n" + s + "\n```\n")
				s = "\n" + s + "\n"
			default:
				markdown.WriteString(s)
			}
			sep := []string{" ", "  ", "\n", "\n\n"}[rng.IntN(4)]
			markdown.WriteString(sep)
			want.WriteString(s + sep)
		}
		if got := visible(t, Format(markdown.String())); got != want.String() {
			t.Fatalf("trial %d: got %d bytes, want %d", trial, len(got), want.Len())
		}
	}
}
