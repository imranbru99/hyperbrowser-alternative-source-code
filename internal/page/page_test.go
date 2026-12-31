package page

import (
	"strings"
	"testing"
	"unicode/utf8"
)

const src = `<html lang="en"><head><title> Lamps </title><base href="/shop/"></head><body><nav><a href="/">Home</a><a href="a.html">A</a></nav>
<script>var x="secret"</script><h1>All <b>lamps</b></h1><p>Bright   and
small</p><ul><li>One</li><li>Two</li></ul><table><tr><th>Name</th><th>Price</th></tr><tr><td>Nora | 2</td><td class="price">54.50</td></tr></table>
<p class="price">12.00</p><a href="javascript:alert(1)">bad</a><img src="x.png" alt="A lamp"><p hidden>not shown</p></body></html>`

func TestReading(t *testing.T) {
	p, err := Read(src, "https://example.com/x/y")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title() != "Lamps" || p.Lang() != "en" {
		t.Error(p.Title(), p.Lang())
	}
	text := p.Text()
	if strings.Contains(text, "secret") || strings.Contains(text, "not shown") || !strings.Contains(text, "Bright and small") || !strings.Contains(text, "Home A") {
		t.Errorf("%q", text)
	}
	md := p.Markdown()
	for _, w := range []string{"# All **lamps**", "- One\n- Two", "| Name | Price |", "Nora \\| 2", "[Home](https://example.com/) [A](https://example.com/shop/a.html)"} {
		if !strings.Contains(md, w) {
			t.Errorf("%q is missing in\n%s", w, md)
		}
	}
	if strings.Contains(md, "javascript:") {
		t.Error("a script as a link")
	}
	for _, l := range p.Links() {
		if !strings.HasPrefix(l.URL, "https://example.com/") {
			t.Error(l)
		}
	}
	f, missing, err := p.Fields(map[string]string{"first": ".price", "all": ".price[]", "to": "nav a@href", "none": ".nothing"})
	if err != nil || f["first"] != "54.50" || len(missing) != 1 || missing[0] != "none" {
		t.Error(f, missing, err)
	}
	if CheckFields(map[string]string{"x": "p >"}) == nil || CheckFields(map[string]string{"": "p"}) == nil {
		t.Error("broken fields were taken")
	}
}

func TestPagesForPeople(t *testing.T) {
	for body, want := range map[string]bool{
		`<form>Sign in <input type=password></form>`: true,
		`<p>Verify you are human</p>`:                true,
		`<div class="g-recaptcha"></div>`:            true,
		`<p>How to build a captcha</p>` + strings.Repeat("<p>A long article about it.</p>", 99): false,
		`<p>Lamps</p>`: false,
	} {
		p, _ := Read("<body>"+body+"</body>", "https://example.com/")
		if got := p.Person(200) != ""; got != want {
			t.Errorf("%.60s: %v", body, got)
		}
	}
	p, _ := Read("<p>x</p>", "https://example.com/")
	if p.Person(401) == "" || p.Person(402) == "" {
		t.Error("401 and 402 ask for somebody")
	}
}

func FuzzRead(f *testing.F) {
	f.Add(src)
	f.Add("<table><tr><td><table><td><pre>\n#x")
	f.Add("<a><b><a href=x>İ</a>\xff")
	f.Add(strings.Repeat("<div>", 3000) + "x")
	f.Fuzz(func(t *testing.T, s string) {
		p, err := Read(s, "https://example.com/")
		if err != nil {
			return
		}
		for _, x := range []string{p.Text(), p.Markdown(), p.Title()} {
			if utf8.ValidString(s) && !utf8.ValidString(x) {
				t.Fatalf("%q", x)
			}
		}
		if strings.Contains(p.Markdown(), "](javascript:") {
			t.Fatal("a script as a link")
		}
		p.Links()
		p.Person(200)
	})
}
