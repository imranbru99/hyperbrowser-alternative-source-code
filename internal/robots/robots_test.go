package robots

import (
	"testing"
	"time"
)

func TestRules(t *testing.T) {
	f := Parse("\ufeff# hello\nUser-agent: other\nDisallow: /\n\nUser-agent: *\nDisallow: /private\nAllow: /private/open\nDisallow: /*.pdf$\nCrawl-delay: 7\nSitemap: https://example.com/map.xml\n")
	for p, want := range map[string]bool{"/": true, "/private": false, "/private/x": false, "/private/open/1": true, "/a.pdf": false, "/a.pdf?x": true, "/robots.txt": true, "/%70rivate": false} {
		if f.Allowed(p) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
	if f.Delay != 7*time.Second || len(f.Sitemaps) != 1 {
		t.Error(f.Delay, f.Sitemaps)
	}
	own := Parse("User-agent: *\nAllow: /\n\nUser-agent: cabstand/1.0\nUser-agent: x\nDisallow: /\n")
	if own.Allowed("/a") {
		t.Error("our own name counts more than everybody")
	}
	if !Parse("User-agent: *\nDisallow:\n").Allowed("/x") || !None().Allowed("/x") || Closed().Allowed("/x") {
		t.Error("nothing, none, closed")
	}
	if !Parse("<html>not a file</html>").Allowed("/x") {
		t.Error("a page instead of a file")
	}
}

func FuzzParse(f *testing.F) {
	f.Add("User-agent: *\nDisallow: /a*b$\n", "/axb")
	f.Add("User-agent: *\nDisallow: /****************a\n", "/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab")
	f.Fuzz(func(t *testing.T, s, p string) {
		at := time.Now()
		x := Parse(s)
		x.Allowed("/" + p)
		if d := time.Since(at); d > 2*time.Second {
			t.Fatal("too slow", d)
		}
		if x.Delay < 0 {
			t.Fatal(x.Delay)
		}
	})
}
