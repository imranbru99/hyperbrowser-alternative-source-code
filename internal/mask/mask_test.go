package mask

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSecretsAreHidden(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxMjM0In0" + ".c2lnbmF0dXJlMTIz"
	for _, s := range []string{"password=hunter22x", `{"api_key": "hunter22x"}`, "Authorization: Bearer hunter22xhunter", "token: hunter22x", "https://a:hunter22x@example.com/", "https://example.com/?token=hunter22x&a=1", "https://example.com/#access_token=hunter22x", "set-cookie: sid=hunter22x"} {
		if got := Text(s); strings.Contains(got, "hunter22x") {
			t.Errorf("%s stayed as %s", s, got)
		}
	}
	if got := Text("got " + jwt + " back"); strings.Contains(got, "eyJ") || !strings.HasPrefix(got, "got ") {
		t.Error(got)
	}
	for _, s := range []string{"GET /practice/lamps 200", "8 lamps on the page", "Reading lamp Nora costs 46.32", "https://example.com/lamps/2?page=3"} {
		if got := Text(s); got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
}

func TestCleanText(t *testing.T) {
	if got := Clean("a\x00b\u202ec\nd\x1b[31m", 50); strings.ContainsAny(got, "\x00\x1b\n\u202e") {
		t.Errorf("%q", got)
	}
	if got := Clean("سلام İstanbul ẞ", 50); got != "سلام İstanbul ẞ" {
		t.Errorf("%q", got)
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{"password=x", "https://a:b@c/?d=e#f", "%zz?a", "\xff\xfe", "İ=1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_ = Text(s)
		for _, x := range []string{Clean(Text(s), 40), Block(s, 40)} {
			if !utf8.ValidString(x) || utf8.RuneCountInString(x) > 41 {
				t.Fatalf("%q -> %q", s, x)
			}
		}
		_ = URL(s)
		if strings.Contains(URL("https://u:sEcReTpW9@h.example/"+strings.ToValidUTF8(s, "")), "sEcReTpW9") {
			t.Fatalf("the sign-in stayed with %q", s)
		}
	})
}
