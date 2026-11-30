package transcript

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	mdFence  = regexp.MustCompile("^\\s*```")
	mdHead   = regexp.MustCompile(`^(#{1,3}) +(.*)$`)
	mdItem   = regexp.MustCompile(`^( *)([-*]|\d+\.) +(.*)$`)
	mdSep    = regexp.MustCompile(`^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	mdLink   = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
	mdBold   = regexp.MustCompile(`\*\*([^*\s](?:[^*]*[^*\s])?)\*\*`)
	mdItalic = regexp.MustCompile(`\*([^*\s](?:[^*]*[^*\s])?)\*`)
)

// Tok is one piece of rendered markdown: text (Tag ""), or the start or, with
// Close, the end of an element named by Tag. A page turns tokens into HTML
// through its template, which escapes every Text and draws only the tags it
// knows, so no input can reach the page as markup. Href is set on an "a" start
// and is always an http or https URL.
type Tok struct {
	Tag, Text, Href string
	Close           bool
}

type mdOut []Tok

func (o *mdOut) text(s string) {
	if s != "" {
		*o = append(*o, Tok{Text: s})
	}
}

// el writes tag around the text s.
func (o *mdOut) el(tag, s string) { o.open(tag); o.text(s); o.shut(tag) }
func (o *mdOut) open(tag string)  { *o = append(*o, Tok{Tag: tag}) }
func (o *mdOut) shut(tag string)  { *o = append(*o, Tok{Tag: tag, Close: true}) }

// Markdown reads the small markdown Claude writes: paragraphs, headings (#,
// ##, ###, as h3 to h5), lists with one nesting level (ul, ol), > quotes,
// ``` blocks (pre, code), tables, **bold** (strong), *italic* (em), `code` and
// [text](http(s) link). An unbalanced marker stays as text.
func Markdown(s string) []Tok {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	var o mdOut
	for i := 0; i < len(lines); {
		l := lines[i]
		switch {
		case strings.TrimSpace(l) == "":
			i++
		case mdFence.MatchString(l):
			i = mdCode(&o, lines, i+1)
		case mdHead.MatchString(l):
			m := mdHead.FindStringSubmatch(l)
			t := "h" + strconv.Itoa(2+len(m[1]))
			o.open(t)
			o.inline(m[2])
			o.shut(t)
			i++
		case strings.HasPrefix(l, "|") && i+1 < len(lines) && mdSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			i = mdTable(&o, lines, i)
		case strings.HasPrefix(l, ">"):
			i = mdQuote(&o, lines, i)
		case mdItem.MatchString(l):
			i = mdList(&o, lines, i)
		default:
			i = mdPara(&o, lines, i)
		}
	}
	return o
}

func mdCode(o *mdOut, lines []string, i int) int {
	var code []string
	for ; i < len(lines) && !mdFence.MatchString(lines[i]); i++ {
		code = append(code, lines[i])
	}
	o.open("pre")
	o.el("code", strings.Join(code, "\n"))
	o.shut("pre")
	return i + 1
}

func mdBlockStart(l string) bool {
	return strings.TrimSpace(l) == "" || mdFence.MatchString(l) || mdHead.MatchString(l) || mdItem.MatchString(l) || strings.HasPrefix(l, ">") || strings.HasPrefix(l, "|")
}

func mdPara(o *mdOut, lines []string, i int) int {
	j := i + 1
	for j < len(lines) && !mdBlockStart(lines[j]) {
		j++
	}
	o.open("p")
	o.inline(strings.Join(lines[i:j], "\n"))
	o.shut("p")
	return j
}

func mdQuote(o *mdOut, lines []string, i int) int {
	var q []string
	for ; i < len(lines) && strings.HasPrefix(lines[i], ">"); i++ {
		q = append(q, strings.TrimPrefix(strings.TrimPrefix(lines[i], ">"), " "))
	}
	o.open("blockquote")
	o.inline(strings.Join(q, "\n"))
	o.shut("blockquote")
	return i
}

func mdList(o *mdOut, lines []string, i int) int {
	tag := func(marker string) string {
		if marker == "-" || marker == "*" {
			return "ul"
		}
		return "ol"
	}
	top, sub, open := "", "", false // the list's tag, the nested list's tag, an item is open
	for ; i < len(lines); i++ {
		m := mdItem.FindStringSubmatch(lines[i])
		if m == nil {
			break
		}
		t := tag(m[2])
		if len(m[1]) >= 2 && top != "" { // one nesting level: deeper items sit at it
			if sub == "" {
				sub = t
				o.open(sub)
			}
			o.open("li")
			o.inline(m[3])
			o.shut("li")
			continue
		}
		if sub != "" {
			o.shut(sub)
			sub = ""
		}
		if open {
			o.shut("li")
		}
		if top == "" {
			top = t
			o.open(top)
		}
		o.open("li")
		o.inline(m[3])
		open = true
	}
	if sub != "" {
		o.shut(sub)
	}
	o.shut("li")
	o.shut(top)
	return i
}

func mdCells(l string) []string {
	cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(l), "|"), "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func mdTable(o *mdOut, lines []string, i int) int {
	row := func(l, tag string) {
		o.open("tr")
		for _, c := range mdCells(l) {
			o.open(tag)
			o.inline(c)
			o.shut(tag)
		}
		o.shut("tr")
	}
	o.open("table")
	o.open("thead")
	row(lines[i], "th")
	o.shut("thead")
	o.open("tbody")
	for i += 2; i < len(lines) && strings.HasPrefix(lines[i], "|"); i++ {
		row(lines[i], "td")
	}
	o.shut("tbody")
	o.shut("table")
	return i
}

// inline writes s with its `code`, links, bold and italic: the leftmost
// marker first, bold before italic, and a code span or link text is not read
// for more.
func (o *mdOut) inline(s string) {
	for s != "" {
		start, end, kind := len(s), 0, ""
		if a := strings.IndexByte(s, '`'); a >= 0 {
			if n := strings.IndexByte(s[a+1:], '`'); n >= 0 {
				start, end, kind = a, a+n+2, "code"
			}
		}
		for _, c := range []struct {
			re   *regexp.Regexp
			kind string
		}{{mdLink, "a"}, {mdBold, "strong"}, {mdItalic, "em"}} {
			if loc := c.re.FindStringIndex(s); loc != nil && loc[0] < start {
				start, end, kind = loc[0], loc[1], c.kind
			}
		}
		if kind == "" {
			o.text(s)
			return
		}
		o.text(s[:start])
		in := s[start:end]
		switch kind {
		case "code":
			o.el("code", in[1:len(in)-1])
		case "a":
			m := mdLink.FindStringSubmatch(in)
			*o = append(*o, Tok{Tag: "a", Href: m[2]})
			o.text(m[1])
			o.shut("a")
		default:
			n := 1 // * is one character, ** two
			if kind == "strong" {
				n = 2
			}
			o.open(kind)
			o.inline(in[n : len(in)-n])
			o.shut(kind)
		}
		s = s[end:]
	}
}
