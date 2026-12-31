package page

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type list struct {
	ordered bool
	n       int
}

// Markdown writes the page as Markdown: headings, paragraphs, lists, tables, quotations, code and links.
func (p *Page) Markdown() string {
	w := &writer{}
	var lists []list
	quote, pre := 0, 0
	links := map[*html.Node]string{}
	start := func() {
		w.block()
		w.prefix = strings.Repeat("> ", quote)
	}
	walk(p.root, func(n *html.Node) bool {
		if n.Type == html.TextNode {
			if pre > 0 {
				w.raw(n.Data)
			} else {
				w.text(inline(n.Data))
			}
			return true
		}
		if skipped(n) {
			return false
		}
		if pre > 0 {
			if n.DataAtom == atom.Br {
				w.raw("\n")
			}
			return true
		}
		switch n.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			start()
			w.mark(strings.Repeat("#", int(n.Data[1]-'0')) + " ")
			w.single = true
		case atom.Br:
			if !w.single {
				w.newline()
			} else {
				w.text(" ")
			}
		case atom.Hr:
			start()
			w.mark("---")
			w.block()
		case atom.Ul, atom.Ol:
			if len(lists) == 0 {
				start()
			}
			l := list{ordered: n.DataAtom == atom.Ol, n: 1}
			if s, err := strconv.Atoi(attr(n, "start")); err == nil && s >= 0 && s < 1e6 {
				l.n = s
			}
			lists = append(lists, l)
		case atom.Li:
			w.line()
			w.prefix = strings.Repeat("> ", quote) + strings.Repeat("  ", max(0, min(len(lists), 12)-1))
			if k := len(lists) - 1; k >= 0 && lists[k].ordered {
				w.mark(strconv.Itoa(lists[k].n) + ". ")
				lists[k].n++
			} else {
				w.mark("- ")
			}
			w.item = true
		case atom.Blockquote:
			if quote < 8 {
				quote++
			}
			start()
		case atom.Pre:
			start()
			w.mark("```")
			w.raw("\n")
			pre++
		case atom.Code, atom.Kbd, atom.Samp:
			w.text("`")
		case atom.B, atom.Strong:
			w.text("**")
		case atom.Table:
			start()
			if t := table(n); t != "" {
				w.raw(t)
				w.block()
			}
			return false
		case atom.Img:
			if a := one(attr(n, "alt")); a != "" {
				if u := p.link(attr(n, "src")); u != "" {
					w.raw("![" + a + "](" + target(u) + ")")
				}
			}
		case atom.A:
			if u := p.link(attr(n, "href")); u != "" && flat(n) != "" {
				links[n] = u
				if p := prevElement(n); p != nil && p.DataAtom == atom.A && w.open && strings.HasSuffix(w.b.String(), ")") {
					w.raw(" ") // a menu without a space in the source
				}
				w.raw("[")
				w.link++
			}
		default:
			if block(n.DataAtom) {
				if w.item && w.fresh { // the first paragraph of a point stays on its line
					w.item = false
				} else if w.link == 0 {
					start()
					if len(lists) > 0 {
						w.prefix = strings.Repeat("> ", quote) + strings.Repeat("  ", min(len(lists), 12))
					}
				} else {
					w.text(" ")
				}
			}
		}
		return true
	}, func(n *html.Node) {
		if n.Type != html.ElementNode || skipped(n) {
			return
		}
		if n.DataAtom == atom.Pre && pre > 0 {
			pre--
			w.fence()
			return
		}
		if pre > 0 {
			return
		}
		switch n.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			w.single = false
			w.block()
		case atom.Ul, atom.Ol:
			if len(lists) > 0 {
				lists = lists[:len(lists)-1]
			}
			if len(lists) == 0 {
				start()
			}
		case atom.Li:
			w.item = false
			w.line()
		case atom.Blockquote:
			w.block()
			if quote > 0 {
				quote--
			}
			w.prefix = strings.Repeat("> ", quote)
		case atom.Code, atom.Kbd, atom.Samp:
			w.text("`")
		case atom.B, atom.Strong:
			w.text("**")
		case atom.A:
			if u, ok := links[n]; ok {
				w.link--
				w.raw("](" + target(u) + ")")
			}
		case atom.Table, atom.Hr, atom.Br, atom.Img:
		default:
			if block(n.DataAtom) && w.link == 0 && !w.fresh {
				w.block()
			}
		}
	})
	return tidy(w.b.String())
}

func target(u string) string {
	return strings.NewReplacer("(", "%28", ")", "%29", " ", "%20", "<", "%3C", ">", "%3E").Replace(u)
}

func one(s string) string {
	return cut(strings.NewReplacer("[", "(", "]", ")").Replace(strings.Join(strings.Fields(s), " ")), 200)
}

// table writes the rows of a table. Tables inside of cells become text.
func table(t *html.Node) string {
	rows, wide := [][]string{}, 0
	walk(t, func(n *html.Node) bool {
		if n != t && skipped(n) {
			return false
		}
		if n.DataAtom != atom.Tr || len(rows) >= 2000 {
			return true
		}
		r := []string{}
		for c := n.FirstChild; c != nil && len(r) < 60; c = c.NextSibling {
			if (c.DataAtom == atom.Td || c.DataAtom == atom.Th) && !skipped(c) {
				r = append(r, strings.ReplaceAll(flat(c), "|", "\\|"))
			}
		}
		if len(r) > 0 {
			rows = append(rows, r)
			wide = max(wide, len(r))
		}
		return false
	}, nil)
	if wide < 2 { // used for the layout
		out := []string{}
		for _, r := range rows {
			if r[0] != "" {
				out = append(out, r[0])
			}
		}
		return strings.Join(out, "\n\n")
	}
	var b strings.Builder
	for i, r := range rows {
		b.WriteString("|")
		for k := range wide {
			v := ""
			if k < len(r) {
				v = r[k]
			}
			b.WriteString(" " + v + " |")
		}
		b.WriteString("\n")
		if i == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", wide) + "\n")
		}
	}
	return b.String()
}

type writer struct {
	b      strings.Builder
	prefix string
	fresh  bool // nothing has been written on this line after its mark
	open   bool // the line has text
	single bool
	item   bool
	link   int
}

func (w *writer) begin() {
	if !w.open {
		w.b.WriteString(w.prefix)
		w.open = true
	}
}

func (w *writer) mark(s string) { w.begin(); w.b.WriteString(s); w.fresh = true }

func (w *writer) text(s string) {
	if !w.open || w.fresh {
		s = strings.TrimLeft(s, " ")
	}
	if s == "" {
		return
	}
	if !w.open && !w.fresh { // a line that would change its meaning gets a mark in front
		if t := strings.TrimLeft(s, " "); strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "+ ") || strings.HasPrefix(t, "```") {
			s = "\\" + t
		}
	}
	w.begin()
	w.b.WriteString(s)
	w.fresh = false
}

func (w *writer) raw(s string) {
	if s != "" {
		w.begin()
		w.b.WriteString(s)
		w.fresh = false
	}
}

func (w *writer) line() {
	if w.open {
		w.b.WriteString("\n")
		w.open, w.fresh = false, false
	}
}

func (w *writer) newline() {
	if w.open && !w.fresh {
		w.line()
	}
}

func (w *writer) block() {
	w.line()
	w.b.WriteString("\n")
}

func (w *writer) fence() {
	if !strings.HasSuffix(w.b.String()[max(0, w.b.Len()-1):], "\n") {
		w.b.WriteString("\n")
	}
	w.b.WriteString(w.prefix + "```\n\n")
	w.open, w.fresh = false, false
}

func tidy(s string) string {
	out, empty, code := []string{}, true, false
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, "> "), "```") {
			code = !code
		}
		if !code {
			l = strings.TrimRight(l, " ")
		}
		bare := strings.Trim(l, "> ") == ""
		if bare && !code {
			if empty {
				continue
			}
			l, empty = "", true
		} else {
			empty = false
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
