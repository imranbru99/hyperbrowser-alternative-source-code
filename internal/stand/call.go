package stand

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/mask"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/page"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/robots"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// fetch gets a small file through the same rules as the browser.
func (s *session) fetch(ctx context.Context, address string, most int64) ([]byte, int, error) {
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		h, p, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		return s.policy.Connect(ctx, h, p)
	}}
	c := &http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	rq, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, 0, err
	}
	rq.Header.Set("User-Agent", s.st.agent(s.spec.About))
	rs, err := c.Do(rq)
	if err != nil {
		return nil, 0, err
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, most))
	return b, rs.StatusCode, err
}

// robots asks a site what may be opened. No file means everything; a site that cannot answer means nothing.
func (s *session) robots(ctx context.Context, u *url.URL) (*robots.File, error) {
	key := u.Scheme + "://" + u.Host
	if f := s.st.robots.get(key); f != nil {
		return f, nil
	}
	b, code, err := s.fetch(ctx, key+"/robots.txt", 500<<10)
	var r guard.Refusal
	if errors.As(err, &r) {
		return nil, r
	}
	f := robots.Closed()
	switch {
	case err == nil && code == 200:
		f = robots.Parse(string(b))
	case err == nil && code >= 400 && code < 500 && code != 429:
		f = robots.None()
	}
	s.st.robots.put(key, f)
	return f, nil
}

func pathOf(u *url.URL) string {
	p := u.EscapedPath()
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// call opens one page, waits until it is quiet and takes what was asked for.
func (s *session) call(c wire.Call) wire.ResultMsg {
	r := wire.ResultMsg{Verdict: "failed", URL: c.URL, Notes: map[string]string{}}
	limit := time.Duration(min(max(c.Seconds, 5), 60)) * time.Second
	ctx, stop := context.WithTimeout(s.ctx, limit+30*time.Second)
	defer stop()
	u, err := guard.Address(c.URL)
	if err != nil {
		r.Verdict, r.Why = "refused", err.Error()
		return r
	}
	may := func(u *url.URL) bool {
		if err := s.policy.Check(u.Hostname(), guard.Port(u)); err != nil {
			r.Verdict, r.Why = "refused", "This address was not opened: "+err.Error()+"."
			return false
		}
		f, err := s.robots(ctx, u)
		if err != nil {
			r.Verdict, r.Why = "refused", "This address was not opened: "+err.Error()+"."
			return false
		}
		r.Delay = int(min(f.Delay, 5*time.Minute) / time.Second)
		if !f.Allowed(pathOf(u)) {
			r.Verdict, r.Why = "robots", "The robots.txt of the site does not allow this page, or the site could not answer for it."
			return false
		}
		return true
	}
	if !may(u) {
		return r
	}
	if c.Sitemap {
		r.Pages, r.Verdict = s.sitemap(ctx, u), "done"
		return r
	}
	var t tab
	for range 100 {
		var ok bool
		if t, ok = s.front(); ok {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if t.sess == "" {
		r.Why = "The browser had no page."
		return r
	}
	var nav struct{ LoaderID, ErrorText string }
	nctx, nstop := context.WithTimeout(ctx, limit)
	defer nstop()
	if err := s.mux.Do(nctx, t.sess, "Page.navigate", map[string]any{"url": u.String()}, &nav); err != nil {
		r.Why = "The page did not answer in time."
		return r
	}
	if nav.ErrorText != "" {
		r.Why = "The page could not be opened: " + mask.Clean(nav.ErrorText, 80)
		if strings.Contains(nav.ErrorText, "ERR_TUNNEL_CONNECTION_FAILED") || s.refused.Load() > 0 {
			r.Why = "The page could not be reached, or it leads to an address that is not allowed."
		}
		if strings.Contains(nav.ErrorText, "ERR_ABORTED") {
			r.Why = "The address is a download, not a page."
		}
		return r
	}
	late := false
wait:
	for {
		select {
		case <-nctx.Done():
			late = true
			break wait
		case x := <-s.loaded:
			if x == t.sess {
				break wait
			}
		}
	}
	if !late {
		s.quiet(nctx)
	}
	if c.WaitFor != "" {
		found := false
		w, _ := json.Marshal(c.WaitFor)
		for nctx.Err() == nil && !found {
			found = s.probe(nctx, t.sess, "!!document.querySelector("+string(w)+")")
			if !found {
				time.Sleep(200 * time.Millisecond)
			}
		}
		if !found {
			r.Notes["wait"] = "What you waited for did not appear."
		}
	}
	if late {
		r.Notes["time"] = "The page had not finished loading. This is what was there."
	}
	_ = s.mux.Do(ctx, t.sess, "Page.stopLoading", nil, nil)
	now, ok := s.tab(t.sess)
	if !ok {
		r.Why = "The page closed itself."
		return r
	}
	s.mu.Lock()
	doc := s.document[t.sess]
	s.mu.Unlock()
	r.Status = doc.status
	r.URL = now.url
	at, err := guard.Address(now.url)
	if err != nil {
		r.Why = "The page did not load."
		return r
	}
	if (at.Host != u.Host || pathOf(at) != pathOf(u)) && !may(at) { // where a redirect has led to
		return r
	}
	if m := doc.mime; m != "" && !strings.HasPrefix(m, "text/") && !strings.Contains(m, "json") && !strings.Contains(m, "xml") {
		r.Why = "The address leads to a file (" + mask.Clean(m, 60) + "), not to a page."
		return r
	}
	ectx, estop := context.WithTimeout(s.ctx, 30*time.Second)
	defer estop()
	var root struct{ Root struct{ NodeID int } }
	var out struct{ OuterHTML string }
	if err = s.mux.Do(ectx, t.sess, "DOM.getDocument", map[string]any{"depth": 0}, &root); err == nil {
		err = s.mux.Do(ectx, t.sess, "DOM.getOuterHTML", map[string]any{"nodeId": root.Root.NodeID}, &out)
	}
	if err != nil {
		r.Why = "The page is so busy that it could not be read."
		return r
	}
	limitTo := func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		r.Cut = true
		return strings.ToValidUTF8(s[:n], "")
	}
	src := limitTo(strings.ToValidUTF8(out.OuterHTML, "�"), 6<<20)
	p, err := page.Read(src, now.url)
	if err != nil {
		r.Why = "The page could not be read."
		return r
	}
	r.Title, r.Lang = mask.Clean(p.Title(), 300), mask.Clean(p.Lang(), 20)
	want := func(k string) bool { return slices.Contains(c.Want, k) }
	if why := p.Person(doc.status); why != "" {
		r.Verdict, r.Why = "person", why
		if want("picture") {
			r.Picture, _ = s.shot(ectx, t.sess)
		}
		return r
	}
	part := p
	r.Links = nil
	if want("links") {
		r.Links = p.Links()
		if len(r.Links) == 5000 {
			r.Cut = true
		}
	}
	if len(c.Fields) > 0 {
		if r.Fields, r.Missing, err = p.Fields(c.Fields); err != nil {
			r.Why = mask.Clean(err.Error(), 300)
			return r
		}
		slices.Sort(r.Missing)
	}
	if want("html") {
		r.HTML = limitTo(src, 2<<20)
	}
	if want("picture") {
		if r.Picture, err = s.shot(ectx, t.sess); err != nil {
			r.Notes["picture"] = "The picture could not be taken."
		}
	}
	if want("pdf") {
		var d struct{ Data string }
		if s.mux.Do(ectx, t.sess, "Page.printToPDF", map[string]any{"printBackground": true}, &d) == nil {
			r.PDF, _ = base64.StdEncoding.DecodeString(d.Data)
		}
		if len(r.PDF) == 0 || len(r.PDF) > 6<<20 {
			r.PDF = nil
			r.Notes["pdf"] = "The PDF could not be made, or it is larger than 6 megabytes."
		}
	}
	if c.Selector != "" { // last, because it takes the page apart
		if part, err = p.Only(c.Selector); err != nil {
			r.Why = mask.Clean(err.Error(), 300)
			return r
		}
	}
	if want("text") {
		r.Text = limitTo(part.Text(), 1<<20)
	}
	if want("markdown") {
		r.MD = limitTo(part.Markdown(), 1<<20)
	}
	r.Verdict = "done"
	return r
}

// quiet waits until hardly anything is being loaded, for at most five seconds.
func (s *session) quiet(ctx context.Context) {
	calm := 0
	for range 50 {
		s.mu.Lock()
		n := len(s.flight)
		s.mu.Unlock()
		if n <= 1 {
			calm++
		} else {
			calm = 0
		}
		if calm == 5 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// probe asks a yes-or-no question in a world that the scripts of the page cannot change.
func (s *session) probe(ctx context.Context, sess, expr string) bool {
	c, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	var tree struct {
		FrameTree struct{ Frame struct{ ID string } }
	}
	var world struct{ ExecutionContextID int }
	var v struct{ Result struct{ Value bool } }
	if s.mux.Do(c, sess, "Page.getFrameTree", nil, &tree) != nil ||
		s.mux.Do(c, sess, "Page.createIsolatedWorld", map[string]any{"frameId": tree.FrameTree.Frame.ID, "worldName": "cabstand"}, &world) != nil ||
		s.mux.Do(c, sess, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": world.ExecutionContextID, "returnByValue": true}, &v) != nil {
		return false
	}
	return v.Result.Value
}

// shot takes a picture of the whole page, down to 8000 points.
func (s *session) shot(ctx context.Context, sess string) ([]byte, error) {
	var m struct {
		CSSContentSize struct{ Width, Height float64 } `json:"cssContentSize"`
	}
	_ = s.mux.Do(ctx, sess, "Page.getLayoutMetrics", nil, &m)
	p := map[string]any{"format": "jpeg", "quality": 70}
	if m.CSSContentSize.Height > 0 {
		p["captureBeyondViewport"] = true
		p["clip"] = map[string]any{"x": 0, "y": 0, "width": min(max(m.CSSContentSize.Width, float64(s.spec.Width)), 3000), "height": min(max(m.CSSContentSize.Height, float64(s.spec.Height)), 8000), "scale": 1}
	}
	var d struct{ Data string }
	if err := s.mux.Do(ctx, sess, "Page.captureScreenshot", p, &d); err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(d.Data)
	if err == nil && len(b) > 5<<20 {
		return nil, errors.New("too large")
	}
	return b, err
}

// sitemap collects addresses from the site maps, those named in robots.txt first.
func (s *session) sitemap(ctx context.Context, u *url.URL) []string {
	f, err := s.robots(ctx, u)
	if err != nil {
		return nil
	}
	queue := slices.Clone(f.Sitemaps)
	if len(queue) == 0 {
		queue = []string{u.Scheme + "://" + u.Host + "/sitemap.xml"}
	}
	out, seen := []string{}, map[string]bool{}
	for n := 0; len(queue) > 0 && n < 20 && len(out) < 5000 && ctx.Err() == nil; n++ {
		at := queue[0]
		queue = queue[1:]
		a, err := guard.Address(at)
		if err != nil || seen[a.String()] {
			continue
		}
		seen[a.String()] = true
		b, code, err := s.fetch(ctx, a.String(), 10<<20)
		if err != nil || code != 200 {
			continue
		}
		pages, more := readSitemap(b)
		queue = append(queue, more...)
		for _, x := range pages {
			if len(out) < 5000 {
				out = append(out, x)
			}
		}
	}
	return out
}

func readSitemap(b []byte) (pages, more []string) {
	if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return
		}
		b, _ = io.ReadAll(io.LimitReader(z, 20<<20))
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	in, loc := "", false
	for {
		t, err := d.Token()
		if err != nil {
			return
		}
		switch x := t.(type) {
		case xml.StartElement:
			switch x.Name.Local {
			case "url", "sitemap":
				in = x.Name.Local
			case "loc":
				loc = x.Name.Space == "" || strings.Contains(x.Name.Space, "sitemap")
			}
		case xml.EndElement:
			loc = false
		case xml.CharData:
			if !loc {
				continue
			}
			v := strings.TrimSpace(string(x))
			if v == "" || len(v) > 2000 {
				continue
			}
			if in == "sitemap" && len(more) < 50 {
				more = append(more, v)
			} else if in == "url" && len(pages) < 5000 {
				pages = append(pages, v)
			}
		}
	}
}
