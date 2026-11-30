package transcript_test

import (
	"html"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/transcript"
)

// render is what the Code page's template makes of tokens, for a readable test.
func render(toks []transcript.Tok) string {
	var b strings.Builder
	for _, k := range toks {
		switch {
		case k.Tag == "":
			b.WriteString(html.EscapeString(k.Text))
		case k.Close:
			b.WriteString("</" + k.Tag + ">")
		case k.Href != "":
			b.WriteString(`<a href="` + html.EscapeString(k.Href) + `">`)
		default:
			b.WriteString("<" + k.Tag + ">")
		}
	}
	return b.String()
}

func TestMarkdown(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a **bold** and *it* and `c<d>`", "<p>a <strong>bold</strong> and <em>it</em> and <code>c&lt;d&gt;</code></p>"},
		{"# One\n## Two\n### Three", "<h3>One</h3><h4>Two</h4><h5>Three</h5>"},
		{"- a\n- b\n  - c\n* d", "<ul><li>a</li><li>b<ul><li>c</li></ul></li><li>d</li></ul>"},
		{"1. a\n2. b\n   - x", "<ol><li>a</li><li>b<ul><li>x</li></ul></li></ol>"},
		{"> q **b**\n> more", "<blockquote>q <strong>b</strong>\nmore</blockquote>"},
		{"```go\nx := a < b\n```\nafter", "<pre><code>x := a &lt; b</code></pre><p>after</p>"},
		{"```\nnever closed **x**", "<pre><code>never closed **x**</code></pre>"},
		{"| a | b |\n|---|:-:|\n| 1 | **2** |", "<table><thead><tr><th>a</th><th>b</th></tr></thead><tbody><tr><td>1</td><td><strong>2</strong></td></tr></tbody></table>"},
		{"see [docs](https://x.io/a?b=1&c=2) now", `<p>see <a href="https://x.io/a?b=1&amp;c=2">docs</a> now</p>`},
		{"one\n\ntwo", "<p>one</p><p>two</p>"},
		{strings.Repeat("[a](https://x.io) ", 12), "<p>" + strings.Repeat(`<a href="https://x.io">a</a> `, 12) + "</p>"},
	} {
		if got := render(transcript.Markdown(c.in)); got != c.want {
			t.Errorf("Markdown(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
	}
}

func TestMarkdownHostileAndUnbalanced(t *testing.T) {
	for _, in := range []string{
		"<script>alert(1)</script>", "[x](javascript:alert(1))", "[x](JaVaScRiPt:alert(1))", "[x](data:text/html,<b>)",
		`[x](https://a.io/"onmouseover="alert(1))`, "<img src=x onerror=alert(1)>", "**<b>x</b>**", "`<i>`",
		"| <u> |\n|--|\n| <s> |", "# <h1>", "> <p>", "- <a href=x>", "[<b>](https://a.io)",
	} {
		out := render(transcript.Markdown(in))
		for _, bad := range []string{"<script", "<img", "<b>", "<i>", "<u>", "<s>", "<h1>", "<a href=x", "onmouseover=\"", "href=\"javascript", "href=\"data"} {
			if strings.Contains(out, bad) {
				t.Errorf("Markdown(%q) = %s, contains %q", in, out, bad)
			}
		}
	}
	for in, want := range map[string]string{
		"2 * 3 * 4":       "<p>2 * 3 * 4</p>",
		"**open":          "<p>**open</p>",
		"a `open":         "<p>a `open</p>",
		"snake_case_name": "<p>snake_case_name</p>",
		"[x](ftp://a.io)": "<p>[x](ftp://a.io)</p>",
	} {
		if got := render(transcript.Markdown(in)); got != want {
			t.Errorf("Markdown(%q) = %q, want %q", in, got, want)
		}
	}
}
