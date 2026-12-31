// Package robots reads robots.txt as RFC 9309 describes it.
package robots

import (
	"bufio"
	"strconv"
	"strings"
	"time"
)

// Name is the word by which site owners address this robot.
const Name = "Cabstand"

type rule struct {
	path  string
	allow bool
}

// File is a robots.txt that has been read.
type File struct {
	rules    []rule
	Delay    time.Duration
	Sitemaps []string
	all      bool // everything is forbidden, because the file could not be fetched
}

// None is used when a site has no such file: everything is allowed.
func None() *File { return &File{} }

// Closed is used when a site could not say what is allowed.
func Closed() *File { return &File{all: true} }

// Parse reads the text. Groups with the name of the robot win over the group for everybody.
func Parse(text string) *File {
	if len(text) > 500<<10 {
		text = text[:500<<10]
	}
	f := &File{}
	var mine, every []rule
	var myDelay, everyDelay time.Duration
	found, agents, inRules := false, []string{}, false
	sc := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	sc.Buffer(make([]byte, 0, 4096), 600<<10)
	for sc.Scan() {
		l, _, _ := strings.Cut(sc.Text(), "#")
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "user-agent":
			if inRules {
				agents, inRules = nil, false
			}
			agents = append(agents, v)
			if token(v) == strings.ToLower(Name) {
				found = true
			}
		case "allow", "disallow", "crawl-delay":
			inRules = true
			for _, a := range agents {
				me := token(a) == strings.ToLower(Name)
				if !me && a != "*" {
					continue
				}
				if k == "crawl-delay" {
					n, err := strconv.ParseFloat(v, 64)
					if err != nil || !(n >= 0 && n <= 86400) {
						continue
					}
					d := time.Duration(n * float64(time.Second))
					if me {
						myDelay = d
					} else {
						everyDelay = d
					}
					continue
				}
				if v == "" {
					continue
				}
				r := rule{plain(v), k == "allow"}
				if me {
					mine = append(mine, r)
				} else {
					every = append(every, r)
				}
			}
		case "sitemap":
			if len(f.Sitemaps) < 50 {
				f.Sitemaps = append(f.Sitemaps, v)
			}
		}
	}
	f.rules, f.Delay = every, everyDelay
	if found {
		f.rules, f.Delay = mine, myDelay
	}
	return f
}

func token(s string) string {
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-') {
			s = s[:i]
			break
		}
	}
	return strings.ToLower(s)
}

// plain writes percent-encoded letters in one way, so that both sides can be compared.
func plain(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				d := byte(n)
				if d >= 'a' && d <= 'z' || d >= 'A' && d <= 'Z' || d >= '0' && d <= '9' || strings.IndexByte("-._~", d) >= 0 {
					b.WriteByte(d)
				} else {
					b.WriteString("%" + string(hex[d>>4]) + string(hex[d&15]))
				}
				i += 2
				continue
			}
		}
		if c > 126 || c <= ' ' {
			b.WriteString("%" + string(hex[c>>4]) + string(hex[c&15]))
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// Allowed reports whether the robot may open a path with its query. The longest rule decides, and at equal length the permission.
func (f *File) Allowed(path string) bool {
	if path == "" || path[0] != '/' {
		path = "/" + path
	}
	if path == "/robots.txt" {
		return true
	}
	if f.all {
		return false
	}
	path = plain(path)
	best, ok := -1, true
	for _, r := range f.rules {
		if n := len(r.path); (n > best || n == best && r.allow) && match(r.path, path) {
			best, ok = n, r.allow
		}
	}
	return ok
}

// match compares a pattern with * and a final $ from the start of the path, in linear time for each star.
func match(p, s string) bool {
	end := strings.HasSuffix(p, "$")
	p = strings.TrimSuffix(p, "$")
	parts := strings.Split(p, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	if len(parts) == 1 {
		return !end || s == ""
	}
	for i, x := range parts[1:] {
		if i == len(parts)-2 && end {
			return strings.HasSuffix(s, x)
		}
		k := strings.Index(s, x)
		if k < 0 {
			return false
		}
		s = s[k+len(x):]
	}
	return true
}
