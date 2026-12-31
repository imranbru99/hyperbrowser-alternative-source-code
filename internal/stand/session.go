package stand

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/cdp"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/mask"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

const (
	mostEvents = 5000
	mostDisk   = 600 << 20
	mostFiles  = 20
)

type tab struct {
	sess, target, url, title string
	kind                     string
	seen                     int64 // rises with every use
}

type request struct{ method, url, kind string }

type session struct {
	st     *Stand
	id     int64
	spec   wire.StartMsg
	dir    string
	policy *guard.Policy
	gate   *gate
	chrome *chrome
	mux    *cdp.Mux
	inbox  chan wire.Msg
	begun  time.Time
	ctx    context.Context
	cancel context.CancelCauseFunc
	over   chan struct{}

	mu       sync.Mutex
	tabs     map[string]*tab // by protocol session
	pages    map[string]bool // by target
	turn     int64
	events   []wire.Event
	written  int
	reqs     map[string]request
	contexts map[string]bool
	files    map[string]string
	loads    map[string]string // downloads that run
	nfiles   int
	held     bool
	watched  bool
	started  bool
	dirty    time.Time
	last     uint64
	lastKept uint64
	keptAt   time.Time
	document map[string]document // main document by protocol session
	flight   map[string]bool
	mem      int64

	requests, refused atomic.Int64
	loaded            chan string
}

type document struct {
	status int
	mime   string
	loader string
}

func (s *session) at() int64 { return time.Since(s.begun).Milliseconds() }

// note adds a line to the recording. Text from pages is cleaned and secrets are hidden here, before it leaves the machine.
func (s *session) note(kind, text, detail string) {
	e := wire.Event{At: s.at(), Kind: kind, Text: mask.Clean(mask.Text(text), 400), Detail: mask.Block(mask.Text(detail), 1500)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirty = time.Now()
	s.written++
	switch {
	case s.written < mostEvents:
		s.events = append(s.events, e)
	case s.written == mostEvents:
		s.events = append(s.events, wire.Event{At: e.At, Kind: "note", Text: "The recording is full. Further lines are left out."})
	}
}

func (s *session) flush() {
	s.mu.Lock()
	es := s.events
	s.events = nil
	s.mu.Unlock()
	for len(es) > 0 {
		n := min(len(es), 200)
		s.st.send(wire.Pack(wire.Events, s.id, 0, es[:n]))
		es = es[n:]
	}
}

type ending struct{ status, why string }

func (e ending) Error() string { return e.why }

// run is the whole life of one browser.
func (s *session) run() {
	defer close(s.over)
	res := wire.EndedMsg{Status: "failed", Why: "The browser could not be started."}
	defer func() {
		s.flush()
		if s.gate != nil {
			s.gate.close()
			res.Bytes = s.gate.bytes.Load()
		}
		res.Requests, res.Blocked, res.Memory = s.requests.Load(), s.refused.Load(), s.mem
		if err := os.RemoveAll(s.dir); err != nil {
			time.Sleep(300 * time.Millisecond)
			_ = os.RemoveAll(s.dir)
		}
		s.st.forget(s.id)
		s.st.send(wire.Pack(wire.Ended, s.id, 0, res))
	}()
	if err := s.open(); err != nil {
		s.st.log("session %d: %v", s.id, err)
		if s.chrome != nil {
			s.mux.Close()
			s.chrome.end()
		}
		return
	}
	defer func() {
		s.mux.Close()
		s.chrome.end()
	}()
	s.st.send(wire.Pack(wire.Started, s.id, 0, nil))
	go s.take()
	go s.pictures()
	if s.spec.First != "" && guard.Openable(s.spec.First) {
		go s.first(s.spec.First)
	}
	if s.spec.Call != nil {
		go func() {
			r := s.call(*s.spec.Call)
			s.flush()
			s.st.send(wire.Pack(wire.Result, s.id, 0, r))
			s.cancel(ending{"done", ""})
		}()
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	limit := time.NewTimer(time.Duration(s.spec.Seconds) * time.Second) // runs on, whatever the clock of the machine does
	defer limit.Stop()
	end := ending{}
	for n := 1; end.status == ""; n++ {
		select {
		case <-s.chrome.gone:
			end = ending{"failed", "The browser stopped by itself."}
			if c, ok := context.Cause(s.ctx).(ending); ok {
				end = c
			}
		case <-limit.C:
			end = ending{"expired", "The time of the session was used up."}
		case <-s.ctx.Done():
			if c, ok := context.Cause(s.ctx).(ending); ok {
				end = c
			} else {
				end = ending{"done", ""}
			}
		case <-tick.C:
			s.flush()
			if n%4 == 0 {
				m := memory(s.chrome.cmd.Process.Pid)
				s.mem = max(s.mem, m)
				if m > s.st.cfg.MemoryMB {
					end = ending{"failed", fmt.Sprintf("The pages used more than %d megabytes of memory.", s.st.cfg.MemoryMB)}
				}
			}
			if n%20 == 0 && size(s.dir) > mostDisk {
				end = ending{"failed", "The pages stored more than 600 megabytes on the machine."}
			}
		}
	}
	s.cancel(end)
	res.Status, res.Why = end.status, end.why
	if s.spec.Profile {
		if jar, err := s.jar(); err == nil {
			res.Jar, res.JarOK = jar, true
		}
	}
}

// first opens a page before anybody is connected.
func (s *session) first(address string) {
	for range 100 {
		if t, ok := s.front(); ok {
			ctx, stop := context.WithTimeout(s.ctx, 30*time.Second)
			defer stop()
			_ = s.mux.Do(ctx, t.sess, "Page.navigate", map[string]any{"url": address}, nil)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func size(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if i, err := d.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

func (s *session) open() error {
	sites, err := guard.ParseSites(strings.Join(s.spec.Sites, "\n"))
	if err != nil {
		return err
	}
	closed, err := guard.ParseSites(strings.Join(s.spec.Closed, "\n"))
	if err != nil {
		return err
	}
	s.policy = &guard.Policy{Sites: sites, Closed: closed, Private: s.st.cfg.Private, Resolve: s.st.cfg.Resolve, Dial: s.st.cfg.Dial}
	ln, err := s.st.listen()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var mu sync.Mutex
	s.gate = newGate(ln, s.policy, func(where, why string) {
		s.refused.Add(1)
		mu.Lock()
		first := !seen[where+why] && len(seen) < 300
		seen[where+why] = true
		mu.Unlock()
		if first {
			s.note("blocked", where, why)
		}
	})
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	o := setup{path: s.st.cfg.Chrome, dir: s.dir, proxy: ln.Addr().String(), agent: s.st.agent(s.spec.About), language: s.spec.Language, zone: s.spec.Zone, width: s.spec.Width, height: s.spec.Height, noSandbox: s.st.cfg.NoSandbox}
	mux := s.mux
	mux.Filter = &cdp.Filter{Agent: o.agent, Mark: s.st.mark(s.spec.About), Profile: s.spec.Profile, File: s.file, MostPages: wire.MostPages, Pages: func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.pages) }}
	mux.Leave = func(int64) {
		go func() { // how the page looked at the end is worth the most
			if s.spec.Record {
				s.picture(1500*time.Millisecond, 0)
			}
			s.cancel(ending{"done", "Closed by the program."})
		}()
	}
	mux.Used = s.used
	mux.Event = s.event
	ready := make(chan struct{})
	c, err := launch(o, func(b []byte) { <-ready; mux.Deliver(b) }, s.st.quiet())
	if err != nil {
		close(ready)
		return err
	}
	s.chrome = c
	close(ready)
	go func() { <-c.gone; mux.Close() }()
	ctx, stop := context.WithTimeout(s.ctx, 30*time.Second)
	defer stop()
	if err := mux.Do(ctx, "", "Browser.getVersion", nil, nil); err != nil {
		return err
	}
	if err := s.downloadRule(ctx, ""); err != nil {
		return err
	}
	if len(s.spec.Jar) > 0 {
		if err := mux.Do(ctx, "", "Storage.setCookies", map[string]any{"cookies": s.pack(s.spec.Jar)}, nil); err != nil {
			return errors.New("the cookies of the profile could not be loaded")
		}
	}
	s.spec.Jar = nil
	if err := mux.Do(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		return err
	}
	return mux.Do(ctx, "", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}, nil)
}

// downloadRule applies to one context of the browser; every new context needs it again.
func (s *session) downloadRule(ctx context.Context, bc string) error {
	p := map[string]any{"behavior": "deny", "eventsEnabled": true}
	if s.spec.Downloads {
		p["behavior"], p["downloadPath"] = "allowAndName", filepath.Join(s.dir, "out")
	}
	if bc != "" {
		p["browserContextId"] = bc
	}
	return s.mux.Do(ctx, "", "Browser.setDownloadBehavior", p, nil)
}

// pack turns kept cookies into the form for the browser. A cookie of one host only stays one.
func (s *session) pack(cs []wire.Cookie) []map[string]any {
	out := []map[string]any{}
	for _, c := range cs {
		m := map[string]any{"name": c.Name, "value": c.Value, "path": c.Path, "httpOnly": c.HTTPOnly, "secure": c.Secure}
		if strings.HasPrefix(c.Domain, ".") {
			m["domain"] = c.Domain
		} else {
			scheme := "http"
			if c.Secure || c.SourceScheme == "Secure" {
				scheme = "https"
			}
			h := c.Domain
			if strings.Contains(h, ":") {
				h = "[" + strings.Trim(h, "[]") + "]"
			}
			m["url"] = scheme + "://" + h + c.Path
		}
		if c.Expires > 0 {
			m["expires"] = c.Expires
		}
		if c.SameSite != "" {
			m["sameSite"] = c.SameSite
		}
		out = append(out, m)
	}
	return out
}

func belongs(domain string, sites []guard.Site) bool {
	d := guard.Host(strings.TrimPrefix(domain, "."))
	return d != "" && slices.ContainsFunc(sites, func(x guard.Site) bool {
		return d == x.Name || strings.HasSuffix(d, "."+x.Name) || strings.HasPrefix(domain, ".") && strings.HasSuffix(x.Name, "."+d)
	})
}

func (s *session) jar() ([]wire.Cookie, error) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	var r struct{ Cookies []wire.Cookie }
	if err := s.mux.Do(ctx, "", "Storage.getCookies", nil, &r); err != nil {
		return nil, err
	}
	sites, err := guard.ParseSites(strings.Join(s.spec.JarSites, "\n"))
	if err != nil {
		return nil, err
	}
	out := []wire.Cookie{}
	for _, c := range r.Cookies {
		if belongs(c.Domain, sites) && len(out) < 500 {
			out = append(out, c)
		}
	}
	return out, nil
}

// file finds a file that was handed to the session. Nothing else on the machine can be sent to a page.
func (s *session) file(name string) (string, error) {
	n := name
	if i := strings.LastIndexAny(n, `/\`); i >= 0 {
		n = n[i+1:]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.files[n]; ok {
		return p, nil
	}
	return "", errors.New("hand the file “" + mask.Clean(n, 80) + "” to the session first")
}

// used writes the acting commands of a program into the recording.
func (s *session) used(method string, p map[string]any, refused string) {
	s.mu.Lock()
	s.dirty = time.Now()
	s.mu.Unlock()
	if refused != "" && strings.HasSuffix(method, ".enable") { // libraries try these at every start
		return
	}
	if refused != "" {
		s.note("blocked", "Command "+mask.Clean(method, 80), refused)
		return
	}
	text := func(k string) string { v, _ := p[k].(string); return v }
	switch method {
	case "Page.navigate":
		s.note("command", "Open "+mask.URL(text("url")), "")
	case "Page.reload":
		s.note("command", "Load the page again", "")
	case "Page.printToPDF":
		s.note("command", "Make a PDF", "")
	case "Page.captureScreenshot":
		s.note("command", "Take a picture", "")
	case "Target.createTarget":
		s.note("command", "New page", "")
	case "Page.setDocumentContent":
		s.note("command", "Write a page of its own", "")
	case "DOM.setFileInputFiles":
		s.note("command", "Choose a file for a form", "")
	case "Input.insertText":
		s.note("command", fmt.Sprintf("Type %d characters", len([]rune(text("text")))), "")
	case "Input.dispatchMouseEvent":
		if text("type") == "mousePressed" {
			s.note("command", fmt.Sprintf("Click at %s, %s", round(p["x"]), round(p["y"])), "")
		}
	case "Input.dispatchKeyEvent":
		if k := text("key"); text("type") != "keyUp" && len([]rune(k)) > 1 { // single letters could be a password
			s.note("command", "Press "+mask.Clean(k, 20), "")
		}
	}
}

func round(v any) string {
	if n, ok := v.(json.Number); ok {
		if f, err := n.Float64(); err == nil && math.Abs(f) < 1e6 {
			return strconv.Itoa(int(math.Round(f)))
		}
	}
	return "?"
}

func (s *session) tab(sess string) (tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tabs[sess]
	if t == nil {
		return tab{}, false
	}
	return *t, true
}

// front is the page that was used last.
func (s *session) front() (tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *tab
	for _, t := range s.tabs {
		if t.kind == "page" && (best == nil || t.seen > best.seen) {
			best = t
		}
	}
	if best == nil {
		return tab{}, false
	}
	return *best, true
}

func (s *session) touch(sess string) {
	s.mu.Lock()
	if t := s.tabs[sess]; t != nil {
		s.turn++
		t.seen = s.turn
	}
	s.mu.Unlock()
}

type targetInfo struct {
	TargetID         string `json:"targetId"`
	Type, Title, URL string
	BrowserContextID string `json:"browserContextId"`
}

// event handles what the browser tells the stand itself. It runs on the reading side and must not wait for answers.
func (s *session) event(sess, method string, raw json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		var e struct {
			SessionID  string
			TargetInfo targetInfo
		}
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		s.attached(e.SessionID, e.TargetInfo)
	case "Target.detachedFromTarget":
		var e struct{ SessionID string }
		_ = json.Unmarshal(raw, &e)
		s.mu.Lock()
		delete(s.tabs, e.SessionID)
		delete(s.document, e.SessionID)
		s.mu.Unlock()
	case "Target.targetCreated", "Target.targetInfoChanged":
		var e struct{ TargetInfo targetInfo }
		if json.Unmarshal(raw, &e) == nil {
			s.target(e.TargetInfo, method == "Target.targetCreated")
		}
	case "Target.targetDestroyed":
		var e struct{ TargetID string }
		_ = json.Unmarshal(raw, &e)
		s.mu.Lock()
		was := s.pages[e.TargetID]
		delete(s.pages, e.TargetID)
		s.mu.Unlock()
		if was {
			s.note("page", "A page was closed", "")
		}
	case "Target.targetCrashed", "Inspector.targetCrashed":
		s.note("error", "A page crashed", "")
		if s.spec.Call != nil {
			s.cancel(ending{"failed", "The page crashed."})
		}
	case "Browser.downloadWillBegin", "Browser.downloadProgress":
		s.download(method, raw)
	case "Page.frameNavigated":
		var e struct {
			Frame struct{ ID, ParentID, URL, LoaderID string }
		}
		if json.Unmarshal(raw, &e) != nil || e.Frame.ParentID != "" {
			return
		}
		s.mu.Lock()
		if t := s.tabs[sess]; t != nil {
			t.url = e.Frame.URL
		}
		s.mu.Unlock()
		s.touch(sess)
		if e.Frame.URL != "about:blank" {
			s.note("open", mask.URL(e.Frame.URL), "")
		}
	case "Page.loadEventFired":
		s.mu.Lock()
		s.dirty = time.Now()
		s.mu.Unlock()
		select {
		case s.loaded <- sess:
		default:
		}
	case "Page.javascriptDialogOpening":
		var e struct{ Message, Type string }
		_ = json.Unmarshal(raw, &e)
		s.note("dialog", "The page shows a window ("+mask.Clean(e.Type, 20)+")", e.Message)
		wait := 10 * time.Second // time for the program to answer
		if s.mux.Clients() == 0 {
			wait = 200 * time.Millisecond
		}
		time.AfterFunc(wait, func() {
			s.mux.Send(sess, "Page.handleJavaScriptDialog", map[string]any{"accept": e.Type == "beforeunload"})
		})
	case "Network.requestWillBeSent":
		var e struct {
			RequestID, Type, LoaderID string
			Request                   struct{ URL, Method string }
		}
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		if strings.HasPrefix(e.Request.URL, "chrome") { // helpers of the browser itself
			return
		}
		s.requests.Add(1)
		s.mu.Lock()
		if len(s.reqs) > 3000 {
			s.reqs = map[string]request{}
		}
		s.reqs[sess+e.RequestID] = request{e.Request.Method, e.Request.URL, e.Type}
		if len(s.flight) < 3000 && e.Type != "EventSource" && e.Type != "WebSocket" {
			s.flight[sess+e.RequestID] = true
		}
		s.mu.Unlock()
	case "Network.webSocketCreated":
		var e struct{ URL string }
		_ = json.Unmarshal(raw, &e)
		s.requests.Add(1)
		s.note("request", "WebSocket "+mask.URL(e.URL), "")
	case "Network.responseReceived":
		var e struct {
			RequestID, Type, LoaderID, FrameID string
			Response                           struct {
				Status   int
				MimeType string
			}
		}
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		s.mu.Lock()
		r, ok := s.reqs[sess+e.RequestID]
		delete(s.reqs, sess+e.RequestID)
		if t := s.tabs[sess]; t != nil && e.Type == "Document" && e.FrameID == t.target {
			s.document[sess] = document{e.Response.Status, e.Response.MimeType, e.LoaderID}
		}
		s.mu.Unlock()
		if ok && strings.HasPrefix(r.url, "http") {
			s.note("request", fmt.Sprintf("%d %s %s", e.Response.Status, mask.Clean(r.method, 12), mask.URL(r.url)), r.kind)
		}
	case "Network.loadingFinished":
		var e struct{ RequestID string }
		_ = json.Unmarshal(raw, &e)
		s.mu.Lock()
		delete(s.flight, sess+e.RequestID)
		s.mu.Unlock()
	case "Network.loadingFailed":
		var e struct {
			RequestID, ErrorText, Type string
			Canceled                   bool
		}
		_ = json.Unmarshal(raw, &e)
		s.mu.Lock()
		r, ok := s.reqs[sess+e.RequestID]
		delete(s.reqs, sess+e.RequestID)
		delete(s.flight, sess+e.RequestID)
		s.mu.Unlock()
		if ok && !e.Canceled && strings.HasPrefix(r.url, "http") {
			s.note("failed", mask.Clean(r.method, 12)+" "+mask.URL(r.url), e.ErrorText)
		}
	case "Runtime.consoleAPICalled":
		var e struct {
			Type string
			Args []struct {
				Value       any
				Description string
			}
		}
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		out := []string{}
		for i, a := range e.Args {
			if i == 10 {
				break
			}
			if a.Value != nil {
				out = append(out, fmt.Sprint(a.Value))
			} else {
				out = append(out, a.Description)
			}
		}
		s.note("console", mask.Clean(e.Type, 20)+": "+strings.Join(out, " "), "")
	case "Runtime.exceptionThrown":
		var e struct {
			ExceptionDetails struct {
				Text      string
				URL       string
				Exception struct{ Description string }
			}
		}
		_ = json.Unmarshal(raw, &e)
		d := e.ExceptionDetails
		if d.Exception.Description != "" {
			d.Text = d.Exception.Description
		}
		l, rest, _ := strings.Cut(d.Text, "\n")
		s.note("error", l, rest)
	}
}

func (s *session) attached(sess string, t targetInfo) {
	s.mu.Lock()
	s.turn++
	s.tabs[sess] = &tab{sess: sess, target: t.TargetID, url: t.URL, title: t.Title, kind: t.Type, seen: s.turn}
	s.mu.Unlock()
	send := func(m string, p any) { s.mux.Send(sess, m, p) }
	switch t.Type {
	case "page", "iframe", "worker", "shared_worker", "service_worker":
		send("Network.enable", map[string]any{"maxTotalBufferSize": 1 << 20, "maxResourceBufferSize": 1 << 20})
		send("Runtime.enable", nil)
		send("Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true})
	}
	if t.Type == "page" {
		send("Page.enable", nil)
		send("Inspector.enable", nil)
		send("Emulation.setDeviceMetricsOverride", map[string]any{"width": s.spec.Width, "height": s.spec.Height, "deviceScaleFactor": 1, "mobile": false})
	}
	send("Runtime.runIfWaitingForDebugger", nil)
}

func (s *session) target(t targetInfo, created bool) {
	if t.BrowserContextID != "" {
		s.mu.Lock()
		known := s.contexts[t.BrowserContextID]
		s.contexts[t.BrowserContextID] = true
		s.mu.Unlock()
		if !known {
			go func() {
				ctx, stop := context.WithTimeout(s.ctx, 10*time.Second)
				defer stop()
				_ = s.downloadRule(ctx, t.BrowserContextID)
			}()
		}
	}
	if t.Type != "page" {
		return
	}
	s.mu.Lock()
	fresh := !s.pages[t.TargetID]
	s.pages[t.TargetID] = true
	n := len(s.pages)
	for _, x := range s.tabs {
		if x.target == t.TargetID && x.kind == "page" {
			x.title, x.url = t.Title, t.URL
		}
	}
	s.mu.Unlock()
	if !guard.Openable(t.URL) && !strings.HasPrefix(t.URL, "chrome-error:") {
		s.refused.Add(1)
		s.note("blocked", mask.URL(t.URL), "Pages of the browser itself and files of the machine stay closed.")
		s.mux.Send("", "Target.closeTarget", map[string]string{"targetId": t.TargetID})
		return
	}
	if fresh && created && n > wire.MostPages {
		s.note("blocked", "One page too many was closed", fmt.Sprintf("A session can have %d open pages.", wire.MostPages))
		s.mux.Send("", "Target.closeTarget", map[string]string{"targetId": t.TargetID})
	}
}

func (s *session) download(method string, raw json.RawMessage) {
	var e struct {
		GUID, URL, SuggestedFilename, State string
		TotalBytes, ReceivedBytes           float64
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	if method == "Browser.downloadWillBegin" {
		if !s.spec.Downloads {
			s.note("download", "A download was refused: "+e.SuggestedFilename, "This session keeps no files.")
			return
		}
		s.mu.Lock()
		s.nfiles++
		full := s.nfiles > mostFiles
		if !full {
			s.loads[e.GUID] = fileName(e.SuggestedFilename)
		}
		s.mu.Unlock()
		if full {
			s.mux.Send("", "Browser.cancelDownload", map[string]string{"guid": e.GUID})
			s.note("download", "A download was refused", fmt.Sprintf("A session keeps %d files.", mostFiles))
		}
		return
	}
	s.mu.Lock()
	name, ok := s.loads[e.GUID]
	if ok && e.State != "inProgress" {
		delete(s.loads, e.GUID)
	}
	s.mu.Unlock()
	if !ok || strings.ContainsAny(e.GUID, "/\\.") {
		return
	}
	if e.State == "inProgress" && max(e.TotalBytes, e.ReceivedBytes) > wire.MostFile {
		s.mu.Lock()
		delete(s.loads, e.GUID)
		s.mu.Unlock()
		s.mux.Send("", "Browser.cancelDownload", map[string]string{"guid": e.GUID})
		s.note("download", name+" is larger than 5 megabytes and was not kept", "")
		return
	}
	if e.State != "completed" {
		return
	}
	go func() {
		p := filepath.Join(s.dir, "out", e.GUID)
		i, err := os.Stat(p)
		if err != nil || i.Size() > wire.MostFile {
			s.note("download", name+" was not kept", "")
			return
		}
		b, err := os.ReadFile(p)
		_ = os.Remove(p)
		if err == nil {
			s.note("download", name, fmt.Sprintf("%d bytes", len(b)))
			s.st.send(wire.Pack(wire.Download, s.id, 0, wire.FileMsg{Name: name, Data: b}))
		}
	}()
}

func fileName(n string) string {
	if i := strings.LastIndexAny(n, `/\`); i >= 0 {
		n = n[i+1:]
	}
	n = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return '_'
		}
		return r
	}, mask.Clean(n, 100))
	n = strings.Trim(n, ". ")
	if n == "" {
		return "file"
	}
	return n
}

// take works through the messages of the server for this session, in their order.
func (s *session) take() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case m := <-s.inbox:
			switch m.T {
			case wire.Open:
				if s.mux.Clients() >= wire.MostClients {
					s.st.send(wire.Pack(wire.Shut, s.id, m.C, nil))
					continue
				}
				c := m.C
				ctx, stop := context.WithTimeout(s.ctx, 10*time.Second)
				err := s.mux.Join(ctx, c, func(b []byte) { s.st.send(wire.Msg{T: wire.Answer, S: s.id, C: c, D: bytes.Clone(b)}) })
				stop()
				if err != nil {
					s.st.send(wire.Pack(wire.Shut, s.id, c, nil))
					continue
				}
				s.note("program", "A program connected", "")
			case wire.Command:
				s.mux.From(m.C, m.D)
			case wire.Shut:
				s.mux.Part(m.C)
				s.note("program", "A program disconnected", "")
			case wire.Hold:
				var h wire.HoldMsg
				_ = json.Unmarshal(m.D, &h)
				s.mu.Lock()
				was := s.held
				s.held = h.On
				s.mu.Unlock()
				if was != h.On {
					if h.On {
						s.note("person", "A person took over", "No pictures are kept until the page is given back.")
					} else {
						s.note("person", "The page was given back", "")
					}
					go s.mux.Hold(h.On)
				}
			case wire.Input:
				var i wire.InputMsg
				if json.Unmarshal(m.D, &i) == nil {
					s.input(i)
				}
			case wire.Watch:
				var w wire.WatchMsg
				_ = json.Unmarshal(m.D, &w)
				s.mu.Lock()
				s.watched, s.last = w.On, 0
				s.mu.Unlock()
			case wire.File:
				var f wire.FileMsg
				if json.Unmarshal(m.D, &f) == nil {
					s.keepFile(f)
				}
			}
		}
	}
}

func (s *session) keepFile(f wire.FileMsg) {
	n := fileName(f.Name)
	s.mu.Lock()
	full := len(s.files) >= mostFiles && s.files[n] == ""
	s.mu.Unlock()
	if full || len(f.Data) > wire.MostFile {
		return
	}
	p := filepath.Join(s.dir, "in", n)
	if os.WriteFile(p, f.Data, 0o600) != nil {
		return
	}
	s.mu.Lock()
	s.files[n] = p
	s.mu.Unlock()
	s.note("file", "“"+n+"” was handed to the session", fmt.Sprintf("%d bytes", len(f.Data)))
}

type key struct {
	code string
	vk   int
	text string
}

var keys = map[string]key{"Enter": {"Enter", 13, "\r"}, "Tab": {"Tab", 9, ""}, "Backspace": {"Backspace", 8, ""}, "Escape": {"Escape", 27, ""}, "Delete": {"Delete", 46, ""}, "ArrowLeft": {"ArrowLeft", 37, ""}, "ArrowUp": {"ArrowUp", 38, ""}, "ArrowRight": {"ArrowRight", 39, ""}, "ArrowDown": {"ArrowDown", 40, ""}, "Home": {"Home", 36, ""}, "End": {"End", 35, ""}, "PageUp": {"PageUp", 33, ""}, "PageDown": {"PageDown", 34, ""}}

// input carries out what a person does while the page is theirs. What was typed is never written down, only how much.
func (s *session) input(i wire.InputMsg) {
	s.mu.Lock()
	held := s.held
	s.dirty = time.Now()
	s.mu.Unlock()
	t, ok := s.front()
	if !held || !ok {
		return
	}
	ctx, stop := context.WithTimeout(s.ctx, 5*time.Second)
	defer stop()
	do := func(m string, p any) { _ = s.mux.Do(ctx, t.sess, m, p, nil) }
	x, y := min(max(i.X, 0), 8000), min(max(i.Y, 0), 8000)
	switch i.Kind {
	case "click":
		for _, k := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
			p := map[string]any{"type": k, "x": x, "y": y}
			if k != "mouseMoved" {
				p["button"], p["clickCount"] = "left", 1
			}
			do("Input.dispatchMouseEvent", p)
		}
		s.note("person", fmt.Sprintf("Clicked at %.0f, %.0f", x, y), "")
	case "type":
		if n := len([]rune(i.Text)); n > 0 && n <= 5000 {
			do("Input.insertText", map[string]any{"text": i.Text})
			s.note("person", fmt.Sprintf("Typed %d characters", n), "")
		}
	case "key":
		k, ok := keys[i.Text]
		if !ok {
			return
		}
		p := map[string]any{"type": "keyDown", "key": i.Text, "code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk}
		if k.text != "" {
			p["text"] = k.text
		}
		do("Input.dispatchKeyEvent", p)
		do("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": i.Text, "code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk})
		s.note("person", "Pressed "+i.Text, "")
	case "scroll":
		do("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": 0, "deltaY": min(max(i.DY, -3000), 3000)})
	case "open":
		u, err := guard.Address(i.Text)
		if err != nil {
			return
		}
		do("Page.navigate", map[string]any{"url": u.String()})
		s.note("person", "Opened "+mask.URL(u.String()), "")
	case "reload":
		do("Page.reload", nil)
		s.note("person", "Loaded the page again", "")
	case "back":
		var h struct {
			CurrentIndex int
			Entries      []struct{ ID int }
		}
		if s.mux.Do(ctx, t.sess, "Page.getNavigationHistory", nil, &h) == nil && h.CurrentIndex > 0 && h.CurrentIndex <= len(h.Entries) {
			do("Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[h.CurrentIndex-1].ID})
			s.note("person", "Went back", "")
		}
	}
}

// pictures takes a picture whenever something may have changed: about once a second for the recording, more often while somebody looks.
func (s *session) pictures() {
	var shot time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		s.mu.Lock()
		watched, held, moved := s.watched, s.held, s.dirty.After(shot)
		s.mu.Unlock()
		age := time.Since(shot)
		if !watched && (held || !s.spec.Record || s.spec.Call != nil) {
			continue
		}
		if !(watched && age > 250*time.Millisecond) && !(age > time.Second && moved) && age < 5*time.Second {
			continue
		}
		at := time.Now()
		if s.picture(6*time.Second, 900*time.Millisecond) {
			shot = at
		}
	}
}

// picture takes one and sends it to those who look, and into the recording unless a person has the page. It reports whether there was a page.
func (s *session) picture(limit, apart time.Duration) bool {
	t, ok := s.front()
	if !ok || t.url == "" || t.url == "about:blank" {
		return false
	}
	s.mu.Lock()
	held := s.held
	s.mu.Unlock()
	ctx, stop := context.WithTimeout(s.ctx, limit)
	defer stop()
	var r struct{ Data string }
	if s.mux.Do(ctx, t.sess, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 55}, &r) != nil {
		return true
	}
	b, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil || len(b) == 0 || len(b) > 3<<20 {
		return true
	}
	h := fnv.New64a()
	_, _ = h.Write(b)
	sum := h.Sum64()
	s.mu.Lock()
	// a person may have come while the picture was taken
	keep := s.spec.Record && s.spec.Call == nil && !s.held && !held && sum != s.lastKept && time.Since(s.keptAt) > apart
	show := s.watched && sum != s.last
	if keep {
		s.lastKept, s.keptAt = sum, time.Now()
	}
	if show {
		s.last = sum
	}
	s.mu.Unlock()
	if keep || show {
		now, ok := s.tab(t.sess)
		if !ok {
			now = t
		}
		var past struct { // knows the title before anybody else
			CurrentIndex int
			Entries      []struct{ URL, Title string }
		}
		if s.mux.Do(ctx, t.sess, "Page.getNavigationHistory", nil, &past) == nil && past.CurrentIndex >= 0 && past.CurrentIndex < len(past.Entries) {
			now.url, now.title = past.Entries[past.CurrentIndex].URL, past.Entries[past.CurrentIndex].Title
		}
		s.st.send(wire.Pack(wire.Frame, s.id, 0, wire.FrameMsg{At: s.at(), URL: mask.URL(now.url), Title: mask.Clean(mask.Text(now.title), 200), Keep: keep, JPEG: b}))
	}
	return true
}
