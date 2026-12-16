package telegram

import (
	"cmp"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type fragment struct {
	text, open, close string
}

// Format returns independently sendable HTML parts of a Markdown answer.
func Format(markdown string) []string {
	fragments := blocks(markdown)
	var plain strings.Builder
	for _, f := range fragments {
		plain.WriteString(f.text)
	}

	var parts []string
	for s := plain.String(); s != ""; {
		n := partSize(s)
		blank := strings.TrimSpace(s[:n]) == ""
		s = s[n:]
		var b strings.Builder
		for n > 0 {
			f := &fragments[0]
			take := min(n, len(f.text))
			b.WriteString(f.open)
			b.WriteString(html.EscapeString(f.text[:take]))
			b.WriteString(f.close)
			n -= take
			f.text = f.text[take:]
			if f.text == "" {
				fragments = fragments[1:]
			}
		}
		if !blank {
			parts = append(parts, b.String())
		}
	}
	return parts
}

// partSize returns a byte offset after the preferred separator, counting runes.
func partSize(s string) int {
	var paragraph, line, space, count int
	for i, r := range s {
		if count == 4096 {
			return cmp.Or(paragraph, line, space, i)
		}
		count++
		switch r {
		case '\n':
			if i > 0 && s[i-1] == '\n' {
				paragraph = i + 1
			}
			line = i + 1
		case ' ':
			space = i + 1
		}
	}
	return len(s)
}

var (
	fence    = regexp.MustCompile("(?m)^```([^`\n]*)\n")
	endFence = regexp.MustCompile("(?m)^```[ \t]*\r?$")
)

func blocks(s string) []fragment {
	var out []fragment
	for {
		m := fence.FindStringSubmatchIndex(s)
		if m == nil {
			return append(out, inline(s)...)
		}
		out = append(out, inline(s[:m[0]])...)
		open, close := "<pre>", "</pre>"
		if lang := strings.Fields(s[m[2]:m[3]]); len(lang) > 0 {
			open += `<code class="language-` + html.EscapeString(lang[0]) + `">`
			close = "</code></pre>"
		}
		code := s[m[1]:]
		s = ""
		if end := endFence.FindStringIndex(code); end != nil {
			s = code[end[1]:]
			code = strings.TrimSuffix(code[:end[0]], "\n")
		}
		if code != "" {
			out = append(out, fragment{code, open, close})
		}
	}
}

// Code is opaque and cannot share an entity with emphasis or a link.
func wrap(fs []fragment, open, close string) {
	for i, f := range fs {
		if f.text != "" && f.open != "<code>" {
			fs[i].open = open + f.open
			fs[i].close = f.close + close
		}
	}
}

var inlineToken = regexp.MustCompile("`[^`\n]+`|" +
	`!?\[([^\[\]\n]+)\]\((https?://[^()\s]+)\)|(_[\pL\pN_-]+_\.[\pL\pN]+)|\*+|_+`)

func inline(s string) []fragment {
	var out []fragment
	var pending []int
	end := 0
	for _, m := range inlineToken.FindAllStringSubmatchIndex(s, -1) {
		start := m[0]
		if start > end {
			out = append(out, fragment{text: s[end:start]})
		}
		end = m[1]
		token := s[start:end]
		switch token[0] {
		case '`':
			out = append(out, fragment{token[1 : len(token)-1], "<code>", "</code>"})
		case '[':
			label := inline(s[m[2]:m[3]])
			for i, f := range label {
				if f.open == "<code>" {
					label[i] = fragment{text: f.text}
				}
			}
			wrap(label, `<a href="`+html.EscapeString(s[m[4]:m[5]])+`">`, "</a>")
			out = append(out, label...)
		case '*', '_':
			before, _ := utf8.DecodeLastRuneInString(s[:start])
			after, _ := utf8.DecodeRuneInString(s[end:])
			word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
			inside := token[0] == '_' && word(before) && word(after)
			// A path can contain /_prod_/ or /*/ and still have emphasis around it.
			inPath := before == '/' && (word(after) || after == '/') || word(before) && after == '/'
			if m[6] >= 0 || inPath || inside || len(token) > 3 {
				out = append(out, fragment{text: token})
				continue
			}
			// Leave unmatched delimiters in the text. A triple can close two levels.
			for token != "" && !unicode.IsSpace(before) && len(pending) > 0 {
				i := pending[len(pending)-1]
				mark := out[i].text
				if !strings.HasPrefix(token, mark) {
					break
				}
				open, close := "<i>", "</i>"
				if len(mark) == 2 {
					open, close = "<b>", "</b>"
				}
				wrap(out[i+1:], open, close)
				out[i].text = ""
				pending = pending[:len(pending)-1]
				token = token[len(mark):]
			}
			for token != "" {
				n := min(2, len(token))
				if !unicode.IsSpace(after) {
					pending = append(pending, len(out))
				}
				out = append(out, fragment{text: token[:n]})
				token = token[n:]
			}
		default:
			out = append(out, fragment{text: token})
		}
	}
	if end < len(s) {
		out = append(out, fragment{text: s[end:]})
	}
	return out
}
