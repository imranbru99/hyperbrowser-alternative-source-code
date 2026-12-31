// Package page turns the HTML of a page into text, Markdown, links and fields. A page is data: nothing in it is carried out.
package page

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// Page is a page that has been read.
type Page struct {
	root *html.Node
	base *url.URL
}

const deepest = 400 // levels; deeper parts are left out

// Read parses a page. address is where it came from.
func Read(s, address string) (*Page, error) {
	n, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return nil, errors.New("the page could not be read")
	}
	u, err := url.Parse(address)
	if err != nil {
		u = &url.URL{}
	}
	p := &Page{root: n, base: u}
	if b := first(n, func(x *html.Node) bool { return x.DataAtom == atom.Base && attr(x, "href") != "" }); b != nil {
		if r, err := u.Parse(attr(b, "href")); err == nil && (r.Scheme == "http" || r.Scheme == "https") {
			p.base = r
		}
	}
	return p, nil
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func has(n *html.Node, k string) bool {
	for _, a := range n.Attr {
		if a.Key == k {
			return true
		}
	}
	return false
}

// walk visits every node without recursion, so that a deep page cannot exhaust the stack.
func walk(root *html.Node, in func(n *html.Node) bool, out func(n *html.Node)) {
	n, depth := root, 0
	for n != nil {
		down := in(n)
		if down && n.FirstChild != nil && depth < deepest {
			n = n.FirstChild
			depth++
			continue
		}
		for {
			if out != nil {
				out(n)
			}
			if n == root {
				return
			}
			if n.NextSibling != nil {
				n = n.NextSibling
				break
			}
			n = n.Parent
			depth--
		}
	}
}

func first(root *html.Node, ok func(*html.Node) bool) *html.Node {
	var found *html.Node
	walk(root, func(n *html.Node) bool {
		if found == nil && ok(n) {
			found = n
		}
		return found == nil
	}, nil)
	return found
}

func skipped(n *html.Node) bool {
	if n.Type == html.CommentNode {
		return true
	}
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Head, atom.Iframe, atom.Object, atom.Textarea, atom.Select, atom.Canvas, atom.Audio, atom.Video, atom.Math:
		return true
	}
	return has(n, "hidden") || attr(n, "aria-hidden") == "true" || noneRe.MatchString(attr(n, "style"))
}

var noneRe = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden`)

func block(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Nav, atom.Aside, atom.Main, atom.Ul, atom.Ol, atom.Li, atom.Table, atom.Tr, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Pre, atom.Blockquote, atom.Figure, atom.Figcaption, atom.Form, atom.Fieldset, atom.Dl, atom.Dt, atom.Dd, atom.Hr, atom.Address, atom.Details, atom.Summary, atom.Body, atom.Caption:
		return true
	}
	return false
}

// Title is the title of the page.
func (p *Page) Title() string {
	if t := first(p.root, func(n *html.Node) bool {
		return n.DataAtom == atom.Title && (n.Parent == nil || n.Parent.DataAtom != atom.Svg)
	}); t != nil && t.FirstChild != nil {
		return strings.Join(strings.Fields(t.FirstChild.Data), " ")
	}
	return ""
}

// Lang is the language the page says it has.
func (p *Page) Lang() string {
	if h := first(p.root, func(n *html.Node) bool { return n.DataAtom == atom.Html }); h != nil {
		if l := attr(h, "lang"); len(l) < 36 {
			return l
		}
	}
	return ""
}

// Only keeps the parts that a selector names.
func (p *Page) Only(sel string) (*Page, error) {
	s, err := Selector(sel)
	if err != nil {
		return nil, err
	}
	ns := cascadia.QueryAll(p.root, s)
	if len(ns) == 0 {
		return nil, errors.New("nothing on the page fits to the selector")
	}
	top := &html.Node{Type: html.ElementNode, DataAtom: atom.Div, Data: "div"}
	taken := map[*html.Node]bool{}
	for _, n := range ns {
		in := false
		for x := n.Parent; x != nil; x = x.Parent {
			in = in || taken[x]
		}
		if in {
			continue
		}
		taken[n] = true
	}
	for _, n := range ns {
		if taken[n] {
			if n.Parent != nil {
				n.Parent.RemoveChild(n)
			}
			top.AppendChild(n)
		}
	}
	return &Page{root: top, base: p.base}, nil
}

// Selector reads a CSS selector.
func Selector(s string) (cascadia.SelectorGroup, error) {
	if s = strings.TrimSpace(s); s == "" || len(s) > 300 {
		return nil, errors.New("a selector has 1 to 300 characters")
	}
	g, err := cascadia.ParseGroup(s)
	if err != nil {
		return nil, errors.New("“" + s + "” is not a CSS selector that can be read")
	}
	return g, nil
}

func (p *Page) link(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "#") {
		return ""
	}
	u, err := p.base.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	u.User, u.Fragment, u.RawFragment = nil, "", ""
	return u.String()
}

// Links lists the addresses of the page, each once.
func (p *Page) Links() []wire.Link {
	out, seen := []wire.Link{}, map[string]bool{}
	walk(p.root, func(n *html.Node) bool {
		if n.DataAtom == atom.A && len(out) < 5000 {
			if u := p.link(attr(n, "href")); u != "" && !seen[u] {
				seen[u] = true
				out = append(out, wire.Link{URL: u, Text: cut(flat(n), 200)})
			}
		}
		return !(n.Type == html.ElementNode && (n.DataAtom == atom.Template || n.DataAtom == atom.Script))
	}, nil)
	return out
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// flat is the text of a node in one line.
func flat(n *html.Node) string {
	var b strings.Builder
	walk(n, func(x *html.Node) bool {
		if x != n && skipped(x) {
			return false
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		} else if x.DataAtom == atom.Br || block(x.DataAtom) || x.DataAtom == atom.Td || x.DataAtom == atom.Th {
			b.WriteByte(' ')
		} else if x.DataAtom == atom.Img {
			b.WriteString(" " + attr(x, "alt") + " ")
		}
		return true
	}, func(x *html.Node) {
		if block(x.DataAtom) {
			b.WriteByte(' ')
		}
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

// Text is what a reader sees, one line for each paragraph, row or point.
func (p *Page) Text() string {
	var b strings.Builder
	pre := 0
	walk(p.root, func(n *html.Node) bool {
		if n.Type == html.TextNode {
			if pre > 0 {
				b.WriteString(n.Data)
			} else {
				b.WriteString(inline(n.Data))
			}
			return true
		}
		if skipped(n) {
			return false
		}
		switch {
		case n.DataAtom == atom.Br || block(n.DataAtom):
			b.WriteByte('\n')
		case n.DataAtom == atom.A:
			if p := prevElement(n); p != nil && p.DataAtom == atom.A && p == n.PrevSibling { // a menu without a space in the source
				b.WriteByte(' ')
			}
		case n.DataAtom == atom.Td || n.DataAtom == atom.Th:
			if prevElement(n) != nil {
				b.WriteByte('\t')
			}
		}
		if n.DataAtom == atom.Pre {
			pre++
		}
		return true
	}, func(n *html.Node) {
		if skipped(n) {
			return
		}
		if n.DataAtom == atom.Pre {
			pre--
		}
		if block(n.DataAtom) {
			b.WriteByte('\n')
		}
	})
	return lines(b.String())
}

func prevElement(n *html.Node) *html.Node {
	for x := n.PrevSibling; x != nil; x = x.PrevSibling {
		if x.Type == html.ElementNode {
			return x
		}
	}
	return nil
}

func inline(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func lines(s string) string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		cells := strings.Split(l, "\t")
		for i := range cells {
			cells[i] = strings.Join(strings.Fields(cells[i]), " ")
		}
		if l = strings.Trim(strings.Join(cells, "\t"), "\t "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Fields reads values by selectors. “.price” takes the text, “a@href” an attribute and “li[]” all that fit.
func (p *Page) Fields(want map[string]string) (map[string]any, []string, error) {
	out, missing := map[string]any{}, []string{}
	for k, s := range want {
		sel, at, all, err := field(s)
		if err != nil {
			return nil, nil, errors.New(k + ": " + err.Error())
		}
		vals := []string{}
		for _, n := range cascadia.QueryAll(p.root, sel) {
			v := ""
			switch at {
			case "":
				v = flat(n)
			case "href", "src":
				v = p.link(attr(n, at))
			default:
				v = strings.TrimSpace(attr(n, at))
			}
			if v != "" {
				vals = append(vals, cut(v, 5000))
			}
			if len(vals) == 1000 || (!all && len(vals) == 1) {
				break
			}
		}
		switch {
		case all:
			out[k] = vals
		case len(vals) > 0:
			out[k] = vals[0]
		default:
			out[k] = nil
		}
		if len(vals) == 0 {
			missing = append(missing, k)
		}
	}
	return out, missing, nil
}

var attrRe = regexp.MustCompile(`^(.*[^\s@])@([a-zA-Z][\w-]*)$`)

func field(s string) (cascadia.SelectorGroup, string, bool, error) {
	s = strings.TrimSpace(s)
	s, all := strings.CutSuffix(s, "[]")
	at := ""
	if m := attrRe.FindStringSubmatch(s); m != nil {
		s, at = m[1], strings.ToLower(m[2])
	}
	g, err := Selector(s)
	return g, at, all, err
}

// CheckFields reports whether every field can be read.
func CheckFields(want map[string]string) error {
	if len(want) > 50 {
		return errors.New("at most 50 fields")
	}
	for k, s := range want {
		if strings.TrimSpace(k) == "" || len(k) > 60 {
			return errors.New("a field needs a name of up to 60 characters")
		}
		if _, _, _, err := field(s); err != nil {
			return errors.New(k + ": " + err.Error())
		}
	}
	return nil
}

var (
	puzzleRe = regexp.MustCompile(`(?i)(recaptcha|hcaptcha|turnstile|arkoselabs|funcaptcha|captcha-delivery|/captcha)`)
	humanRe  = regexp.MustCompile(`(?i)(are you a (human|robot)|verify (that )?you are (a )?human|confirm (that )?you are (a )?human|not a robot|unusual traffic|checking your browser|enter the characters you see|complete the security check|press (and|&) hold)`)
)

// Person says why a page asks for a person, or nothing when it does not. Such a page is never worked around.
func (p *Page) Person(status int) string {
	pass, puzzle := false, false
	walk(p.root, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		switch n.DataAtom {
		case atom.Input:
			if strings.EqualFold(attr(n, "type"), "password") {
				pass = true
			}
		case atom.Iframe, atom.Img:
			if puzzleRe.MatchString(attr(n, "src")) {
				puzzle = true
			}
		}
		for _, c := range strings.Fields(attr(n, "class") + " " + attr(n, "id")) {
			switch strings.ToLower(c) {
			case "g-recaptcha", "h-captcha", "cf-turnstile", "captcha", "px-captcha", "challenge-form":
				puzzle = true
			}
		}
		return n.DataAtom != atom.Script && n.DataAtom != atom.Template
	}, nil)
	text := p.Text()
	small := len([]rune(text)) < 1500
	switch {
	case humanRe.MatchString(text) && (small || puzzle), puzzle && (small || status >= 400):
		return "The page wants to know whether a person is there."
	case status == 401 || status == 407:
		return "The page asks for a sign-in."
	case pass && small:
		return "The page asks for a sign-in."
	case status == 402:
		return "The page asks for a payment."
	}
	return ""
}
