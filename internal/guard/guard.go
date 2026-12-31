// Package guard decides which addresses a browser may reach. The machine that runs the browser enforces it.
package guard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// Refusal explains why an address was not opened.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Host brings a host name into one form: lower case, ASCII, no final dot. Empty means that it is not a host.
func Host(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1 && s[0] == '[' && s[len(s)-1] == ']' {
		s = s[1 : len(s)-1]
	}
	s = strings.TrimSuffix(s, ".")
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.WithZone("").Unmap().String()
	}
	if s == "" || strings.ContainsAny(s, ":/\\@?# \t\r\n%") {
		return ""
	}
	a, err := idna.Lookup.ToASCII(s)
	if err != nil { // names with an underscore are used in practice
		if strings.ContainsFunc(s, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_')
		}) {
			return ""
		}
		a = strings.ToLower(s)
	}
	if len(a) > 253 || strings.Contains("."+a+".", "..") {
		return ""
	}
	return a
}

// Site is one entry of a list of sites: "example.com", "*.example.com" or "example.com:8443".
type Site struct {
	Name string
	Port string
	Sub  bool // also everything below the name, but not the name itself
}

// ParseSite reads one entry.
func ParseSite(s string) (Site, error) {
	s = strings.TrimSpace(s)
	bad := Refusal("“" + short(s) + "” is not a site. Write a name such as example.com, or *.example.com for everything below it.")
	if i := strings.Index(s, "://"); i >= 0 {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || strings.Trim(u.Path, "/") != "" {
			return Site{}, bad
		}
		s = u.Host
	}
	var out Site
	if rest, ok := strings.CutPrefix(s, "*."); ok {
		s, out.Sub = rest, true
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return Site{}, bad
		}
		s, out.Port = h, strconv.Itoa(n)
	}
	out.Name = Host(s)
	if out.Name == "" {
		return Site{}, bad
	}
	if _, err := netip.ParseAddr(out.Name); err == nil && out.Sub {
		return Site{}, bad
	}
	if out.Sub && !strings.Contains(out.Name, ".") {
		return Site{}, Refusal("“*." + out.Name + "” covers a whole ending. Name the sites.")
	}
	return out, nil
}

func (s Site) String() string {
	n := s.Name
	if strings.Contains(n, ":") {
		n = "[" + n + "]"
	}
	if s.Sub {
		n = "*." + n
	}
	if s.Port != "" {
		n += ":" + s.Port
	}
	return n
}

// Match reports whether the entry covers a host and port. The host has to be in the form of Host.
func (s Site) Match(host, port string) bool {
	if s.Port != "" && s.Port != port {
		return false
	}
	if s.Sub {
		return strings.HasSuffix(host, "."+s.Name)
	}
	return host == s.Name
}

// ParseSites reads a list with one entry per line, or separated by commas or spaces.
func ParseSites(s string) ([]Site, error) {
	out := []Site{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t' || r == ';' }) {
		x, err := ParseSite(f)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(out) > 100 {
		return nil, Refusal("A list can have at most 100 sites.")
	}
	return out, nil
}

// Join writes a list back.
func Join(ss []Site) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.String()
	}
	return strings.Join(out, "\n")
}

// Covers reports whether every address that inner allows is also allowed by outer.
func Covers(outer, inner []Site) bool {
	for _, i := range inner {
		if !slices.ContainsFunc(outer, func(o Site) bool {
			if o.Port != "" && o.Port != i.Port {
				return false
			}
			if i.Sub {
				return o.Sub && (i.Name == o.Name || strings.HasSuffix(i.Name, "."+o.Name))
			}
			return o.Match(i.Name, i.Port)
		}) {
			return false
		}
	}
	return true
}

func matchAny(ss []Site, host, port string) bool {
	return slices.ContainsFunc(ss, func(s Site) bool { return s.Match(host, port) })
}

// Policy is what one browser may reach.
type Policy struct {
	Sites   []Site // empty: every public site
	Closed  []Site // never, whatever Sites says
	Private []Site // private addresses the owner of the machine has opened, by name
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Check looks at the name and the port. The address behind the name is checked when connecting.
func (p *Policy) Check(host, port string) error {
	h := Host(host)
	n, err := strconv.Atoi(port)
	if h == "" || err != nil || n < 1 || n > 65535 {
		return Refusal("not an address")
	}
	if matchAny(p.Closed, h, port) {
		return Refusal("this site is closed for all browsers")
	}
	if len(p.Sites) > 0 && !matchAny(p.Sites, h, port) {
		return Refusal("not on the list of allowed sites")
	}
	if matchAny(p.Private, h, port) {
		return nil
	}
	if n != 80 && n != 443 && n < 1024 {
		return Refusal("port " + port + " is not used for web pages")
	}
	if ip, err := netip.ParseAddr(h); err == nil && !Public(ip) {
		return Refusal("a private address")
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return Refusal("a private address")
	}
	return nil
}

// Connect opens a connection. It looks the name up once and connects to exactly the address it has checked.
func (p *Policy) Connect(ctx context.Context, host, port string) (net.Conn, error) {
	if err := p.Check(host, port); err != nil {
		return nil, err
	}
	h := Host(host)
	private := matchAny(p.Private, h, port)
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(h); err == nil {
		ips = []netip.Addr{ip}
	} else {
		look := p.Resolve
		if look == nil {
			look = func(ctx context.Context, host string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			}
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if ips, err = look(c, h); err != nil || len(ips) == 0 {
			return nil, errors.New("the name was not found")
		}
	}
	dial := p.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	if !private { // one private address among them is enough to refuse the name
		for _, ip := range ips {
			if !Public(ip) {
				return nil, Refusal("the name leads to a private address")
			}
		}
	}
	err := errors.New("no address")
	for i, ip := range ips {
		if i == 4 {
			break
		}
		var c net.Conn
		if c, err = dial(ctx, "tcp", net.JoinHostPort(ip.Unmap().WithZone("").String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no connection: %w", err)
}

var reserved = func() (ns []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b::/32", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fec0::/10"} {
		ns = append(ns, netip.MustParsePrefix(s))
	}
	return ns
}()

// Public reports whether an address belongs to the public internet.
func Public(ip netip.Addr) bool {
	ip = ip.WithZone("").Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
		return false
	}
	return !slices.ContainsFunc(reserved, func(n netip.Prefix) bool { return n.Contains(ip) })
}

// Address checks what somebody wants to open: only http and https, no sign-in inside of the address.
func Address(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if len(s) > 4000 {
		return nil, Refusal("The address is too long.")
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
		return nil, Refusal("Write a full address that begins with http:// or https://.")
	}
	if u.User != nil {
		return nil, Refusal("Leave the user name and password out of the address.")
	}
	h := Host(u.Hostname())
	if h == "" {
		return nil, Refusal("“" + short(u.Hostname()) + "” is not a host name.")
	}
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	if p := u.Port(); p != "" {
		h += ":" + p
	}
	u.Host = h
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// Port is the port of an address.
func Port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" || u.Scheme == "ws" {
		return "80"
	}
	return "443"
}

// Openable reports whether a program may send a page to this address. Pages of the browser itself and files are not.
func Openable(s string) bool {
	s = strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
	s = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	i := strings.IndexByte(s, ':')
	if s == "" {
		return true
	}
	if i < 0 {
		return false
	}
	switch strings.ToLower(s[:i]) {
	case "http", "https", "data", "blob":
		return true
	case "about":
		r := strings.ToLower(s[i+1:])
		return r == "blank" || r == "srcdoc" || strings.HasPrefix(r, "blank#") || strings.HasPrefix(r, "blank?")
	}
	return false
}

func short(s string) string {
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}
