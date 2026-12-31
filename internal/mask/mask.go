// Package mask hides passwords, keys and tokens before something is stored or shown.
package mask

import (
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Hidden stands where a secret was.
const Hidden = "[hidden]"

var (
	secretName = regexp.MustCompile(`(?i)(pass(word|wd|phrase|code)?|pwd|secret|token|api[_-]?key|access[_-]?key|\bkey\b|auth|session|sess(ion)?id|\bsid\b|\bcode\b|otp|\bpin\b|signature|\bsig\b|credential|jwt|bearer|csrf|xsrf|nonce|state|ticket)`)
	jwt        = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}(\.[A-Za-z0-9_-]*)?`)
	bearer     = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{8,}`)
	prefixed   = regexp.MustCompile(`\b(sk|pk|rk|st|ct|ghp|gho|ghs|ghu|github_pat|glpat|xox[abprs]|AKIA|ASIA|AIza|whsec|shpat)[_-]?[A-Za-z0-9_-]{12,}`)
	header     = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|(?:set-)?cookie)(["']?\s*[:=]\s*["']?)[^"'\r\n]+`)
	pair       = regexp.MustCompile(`(?i)(["']?[\w.-]*(?:pass(?:word|wd|phrase|code)?|pwd|secret|token|api[_-]?key|access[_-]?key|authorization|cookie|session[_-]?id|otp|credential)[\w.-]*["']?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s,;&}\]]+)`)
	address    = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>` + "`" + `]+`)
	long       = regexp.MustCompile(`[A-Za-z0-9_+/=-]{32,}`)
)

// Text hides what looks like a secret in a line of a program or a page.
func Text(s string) string {
	s = address.ReplaceAllStringFunc(s, URL)
	s = header.ReplaceAllString(s, "${1}${2}"+Hidden)
	s = pair.ReplaceAllString(s, "${1}"+Hidden)
	s = bearer.ReplaceAllString(s, "$1 "+Hidden)
	s = jwt.ReplaceAllString(s, Hidden)
	s = prefixed.ReplaceAllString(s, Hidden)
	return long.ReplaceAllStringFunc(s, func(x string) string {
		if random(x) {
			return Hidden
		}
		return x
	})
}

// URL hides sign-ins, secret parameters and long random parts of an address. What remains can still be read.
func URL(s string) string {
	if i := strings.IndexByte(s, ':'); i > 0 && (strings.EqualFold(s[:i], "data") || strings.EqualFold(s[:i], "blob") || strings.EqualFold(s[:i], "javascript")) {
		if len(s) > 60 {
			return Clean(s[:60], 60) + "…"
		}
		return Clean(s, 60)
	}
	u, err := url.Parse(s)
	if err != nil {
		if a, b, ok := strings.Cut(s, "//"); ok { // a broken address can still have a sign-in
			host := b[:len(b)-len(strings.TrimLeftFunc(b, func(r rune) bool { return r != '/' && r != '?' && r != '#' }))]
			if i := strings.LastIndexByte(host, '@'); i >= 0 {
				s = a + "//" + Hidden + b[i:]
			}
		}
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			return Clean(s[:i], 300) + Hidden
		}
		return Clean(s, 300)
	}
	if u.User != nil {
		u.User = nil
		s = strings.Replace(u.String(), "//", "//"+Hidden+"@", 1)
	}
	head, frag, hasFrag := strings.Cut(s, "#")
	head, query, hasQuery := strings.Cut(head, "?")
	parts := strings.Split(head, "/")
	for i, p := range parts {
		if i > 2 && random(p) {
			parts[i] = Hidden
		}
	}
	out := strings.Join(parts, "/")
	if hasQuery {
		out += "?" + params(query)
	}
	if hasFrag {
		if strings.ContainsAny(frag, "=&") {
			out += "#" + params(frag)
		} else if random(frag) {
			out += "#" + Hidden
		} else {
			out += "#" + frag
		}
	}
	return Clean(out, 1500)
}

func params(q string) string {
	ps := strings.Split(q, "&")
	for i, p := range ps {
		k, v, ok := strings.Cut(p, "=")
		name, err := url.QueryUnescape(k)
		if err != nil {
			name = k
		}
		if val, err := url.QueryUnescape(v); err == nil {
			v = val
		}
		switch {
		case ok && v != "" && (secretName.MatchString(name) || random(v) || strings.Contains(v, "@") || jwt.MatchString(v) || prefixed.MatchString(v)):
			ps[i] = k + "=" + Hidden
		case !ok && random(name):
			ps[i] = Hidden
		}
	}
	return strings.Join(ps, "&")
}

// random reports whether a word looks like made by a machine: long, mixed and without order.
func random(s string) bool {
	n := len(s)
	if n < 20 || strings.Contains(s, " ") {
		return false
	}
	var digit, upper, lower int
	count := map[rune]int{}
	for _, r := range s {
		count[r]++
		switch {
		case r >= '0' && r <= '9':
			digit++
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		}
	}
	e := 0.0
	for _, c := range count {
		p := float64(c) / float64(n)
		e -= p * math.Log2(p)
	}
	kinds := 0
	for _, k := range []int{digit, upper, lower} {
		if k > 0 {
			kinds++
		}
	}
	return kinds > 1 && digit >= 3 && e > 3.2 || kinds == 3 && e > 4
}

// Clean makes a text from outside safe for one line: no control or direction characters, valid letters, a limited length.
func Clean(s string, most int) string {
	return clean(s, most, false)
}

// Block is Clean for a text with several lines.
func Block(s string, most int) string { return clean(s, most, true) }

func clean(s string, most int, lines bool) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.ToValidUTF8(s, "�") {
		if n == most {
			b.WriteRune('…')
			break
		}
		switch {
		case r == '\n' && lines:
		case r == '\r' && lines:
			continue
		case r == '\t', r == '\n', r == '\r':
			r = ' '
		case unicode.IsControl(r), r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c, r == 0xfeff, r == utf8.RuneError:
			continue
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
