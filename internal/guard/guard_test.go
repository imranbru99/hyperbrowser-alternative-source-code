package guard

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestSites(t *testing.T) {
	for in, want := range map[string]string{"Example.COM": "example.com", "*.example.com": "*.example.com", "example.com:8443": "example.com:8443", "[::1]:80": "[::1]:80", "bücher.example": "xn--bcher-kva.example", "example.com.": "example.com", "1.2.3.4": "1.2.3.4"} {
		if s, err := ParseSite(in); err != nil || s.String() != want {
			t.Errorf("%s: %v %v", in, s, err)
		}
	}
	for _, in := range []string{"", "*", "*.", "https://example.com/a b", "exa mple.com", "example.com:99999", "a@b.example", "*.*.com", "exam\u202eple.com", "example.com:0"} {
		if s, err := ParseSite(in); err == nil {
			t.Errorf("%q was taken as %v", in, s)
		}
	}
	x, _ := ParseSite("*.example.com")
	if x.Match("example.com", "443") || !x.Match("a.b.example.com", "443") || x.Match("badexample.com", "443") {
		t.Error("everything below, but not the name and not its neighbours")
	}
	list := func(s string) []Site {
		l, err := ParseSites(s)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if !Covers(list("*.example.com example.com"), list("a.example.com example.com:8443")) || Covers(list("example.com:443"), list("example.com")) || Covers(list("a.example.com"), list("*.example.com")) {
		t.Error("covers")
	}
}

func TestPublicAddresses(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0", "100.64.0.1", "::1", "::", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::", "224.0.0.1", "255.255.255.255", "198.18.0.1", "192.0.2.1"} {
		if Public(netip.MustParseAddr(s)) {
			t.Errorf("%s counts as public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "2606:4700::1111"} {
		if !Public(netip.MustParseAddr(s)) {
			t.Errorf("%s counts as private", s)
		}
	}
}

func TestAddresses(t *testing.T) {
	for _, s := range []string{"file:///etc/passwd", "chrome://settings", "view-source:https://example.com", "javascript:alert(1)", "https://user:pass@example.com", "//example.com", "example.com", "", "ftp://example.com", "https://", "data:text/html,x", "https:///x", "devtools://x"} {
		if _, err := Address(s); err == nil {
			t.Errorf("%q was taken", s)
		}
		if s != "data:text/html,x" && s != "" && !strings.HasPrefix(s, "https:") && Openable(s) {
			t.Errorf("%q can be opened", s)
		}
	}
	if u, err := Address("https://Example.com/a?b=1#c"); err != nil || Port(u) != "443" {
		t.Error(u, err)
	}
}

// A name that answers with a public address first and a private one later, or with both at once, leads nowhere private.
func TestOneLookup(t *testing.T) {
	asked, dialed := 0, ""
	p := &Policy{Resolve: func(context.Context, string) ([]netip.Addr, error) {
		asked++
		if asked == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}, Dial: func(_ context.Context, _, a string) (net.Conn, error) {
		dialed = a
		c, _ := net.Pipe()
		return c, nil
	}}
	c, err := p.Connect(t.Context(), "turning.example", "443")
	if err != nil || dialed != "93.184.216.34:443" || asked != 1 {
		t.Fatal(err, dialed, asked)
	}
	_ = c.Close()
	dialed = ""
	if _, err := p.Connect(t.Context(), "turning.example", "443"); err == nil || dialed != "" {
		t.Error("the second answer was private", dialed)
	}
	p.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.1")}, nil
	}
	if _, err := p.Connect(t.Context(), "both.example", "443"); err == nil || dialed != "" {
		t.Error("one private address refuses the name", dialed)
	}
	for _, h := range []string{"2130706433", "0x7f.1", "017700000001", "127.1", "localhost", "a.localhost", "[::1]", "::ffff:127.0.0.1"} {
		p.Resolve = func(_ context.Context, h string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		if _, err := p.Connect(t.Context(), h, "80"); err == nil {
			t.Errorf("%s was connected", h)
		}
	}
}

func FuzzParseSite(f *testing.F) {
	for _, s := range []string{"example.com", "*.a.b:80", "[::1]:3", "ü.x", "1.2.3.4"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		x, err := ParseSite(s)
		if err != nil {
			return
		}
		y, err := ParseSite(x.String())
		if err != nil || y != x {
			t.Fatalf("%q became %v and then %v (%v)", s, x, y, err)
		}
		if strings.ContainsAny(x.String(), " \n\r\t/@") {
			t.Fatalf("%q is not clean: %q", s, x)
		}
	})
}
