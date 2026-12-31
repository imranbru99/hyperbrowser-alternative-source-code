package stand

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// house is a server that speaks with one stand, and a small internet of local pages.
type house struct {
	t     *testing.T
	st    *Stand
	stop  context.CancelFunc
	down  chan struct{}
	conn  chan *websocket.Conn
	line  *websocket.Conn
	mu    sync.Mutex
	msgs  []wire.Msg
	keep  []int64
	next  int64
	hits  map[string]int
	seen  map[string]http.Header
	names map[string][]string
	dials []string
	back  *httptest.Server
	inner *httptest.Server // stands for the private network
	mux   *http.ServeMux
}

func browser(t *testing.T) string {
	p, err := Find(os.Getenv("CHROME"))
	if err != nil {
		t.Skip("no browser on this machine")
	}
	if os.Geteuid() == 0 {
		t.Skip("a browser with its sandbox does not run as root")
	}
	return p
}

func newHouse(t *testing.T, change func(*Config)) *house {
	path := browser(t)
	h := &house{t: t, conn: make(chan *websocket.Conn, 4), hits: map[string]int{}, seen: map[string]http.Header{}, mux: http.NewServeMux(), down: make(chan struct{})}
	h.names = map[string][]string{"shop.test": {"93.184.216.34"}, "other.test": {"93.184.216.35"}, "evil.test": {"127.0.0.1"}, "mixed.test": {"93.184.216.34", "10.0.0.7"}, "six.test": {"::1"}, "mapped.test": {"::ffff:127.0.0.1"}, "cdn.shop.test": {"93.184.216.36"}}
	h.back = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.hits[r.Host+r.URL.Path]++
		h.seen[r.URL.Path] = r.Header.Clone()
		h.mu.Unlock()
		h.mux.ServeHTTP(w, r)
	}))
	h.inner = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.hits["INNER"]++
		h.mu.Unlock()
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = io.WriteString(w, "the secret of the house")
	}))
	srv := httptest.NewServer(http.HandlerFunc(h.accept))
	cfg := Config{Server: srv.URL, Token: "st_test", Dir: folder(t), Chrome: path, Capacity: 3, Resolve: h.resolve, Dial: h.dial, Patience: 3 * time.Second, Debug: os.Getenv("DEBUG") != ""}
	if change != nil {
		change(&cfg)
	}
	st, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.st = st
	ctx, stop := context.WithCancel(context.Background())
	h.stop = stop
	go func() { defer close(h.down); _ = st.Run(ctx) }()
	h.until("the line", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.line != nil })
	t.Cleanup(func() {
		stop()
		select {
		case <-h.down:
		case <-time.After(20 * time.Second):
			t.Error("the stand did not stop")
		}
		srv.CloseClientConnections()
		srv.Close()
		h.back.CloseClientConnections()
		h.back.Close()
		h.inner.Close()
		if left := leftover(cfg.Dir); left != "" {
			t.Errorf("left behind: %s", left)
		}
	})
	return h
}

// folder is a scratch folder with a short path.
func folder(t *testing.T) string {
	d, err := os.MkdirTemp("", "c")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// leftover looks for processes and folders of a stand.
func leftover(dir string) string {
	out := []string{}
	ds, _ := os.ReadDir("/proc")
	for _, d := range ds {
		b, _ := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		if strings.Contains(string(b), dir+"/") {
			out = append(out, d.Name())
		}
	}
	es, _ := filepath.Glob(filepath.Join(dir, "s-*"))
	return strings.Join(append(out, es...), " ")
}

func (h *house) accept(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer st_test" {
		http.Error(w, "no", 401)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(wire.MostMessage)
	ctx := context.Background()
	m, err := read(ctx, c)
	if err != nil {
		return
	}
	h.mu.Lock()
	h.msgs = append(h.msgs, m)
	keep := h.keep
	h.mu.Unlock()
	if write(ctx, c, wire.Pack(wire.Welcome, 0, 0, wire.WelcomeMsg{Name: "test", Keep: keep})) != nil {
		return
	}
	h.mu.Lock()
	h.line = c
	h.mu.Unlock()
	for {
		m, err := read(ctx, c)
		if err != nil {
			h.mu.Lock()
			if h.line == c {
				h.line = nil
			}
			h.mu.Unlock()
			return
		}
		h.mu.Lock()
		h.msgs = append(h.msgs, m)
		h.mu.Unlock()
	}
}

func (h *house) resolve(_ context.Context, host string) ([]netip.Addr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []netip.Addr{}
	for _, s := range h.names[host] {
		out = append(out, netip.MustParseAddr(s))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no such name")
	}
	return out, nil
}

// dial leads public addresses to the local pages, and private ones to where they really are.
func (h *house) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	h.mu.Lock()
	h.dials = append(h.dials, addr)
	h.mu.Unlock()
	if strings.HasPrefix(addr, "93.184.216.") {
		addr = strings.TrimPrefix(h.back.URL, "http://")
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

func (h *house) until(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	h.t.Fatalf("waited too long for %s", what)
}

func (h *house) send(m wire.Msg) {
	h.t.Helper()
	h.mu.Lock()
	c := h.line
	h.mu.Unlock()
	if err := write(context.Background(), c, m); err != nil {
		h.t.Fatal(err)
	}
}

func (h *house) find(s int64, t string) (wire.Msg, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.msgs {
		if m.S == s && m.T == t {
			return m, true
		}
	}
	return wire.Msg{}, false
}

func (h *house) begin(spec wire.StartMsg) int64 {
	h.t.Helper()
	h.next++
	id := h.next
	if spec.Seconds == 0 {
		spec.Seconds = 60
	}
	if spec.Width == 0 {
		spec.Width, spec.Height = 1000, 700
	}
	spec.About = "https://robot.test/robot"
	h.send(wire.Pack(wire.Start, id, 0, spec))
	return id
}

func (h *house) started(id int64) {
	h.t.Helper()
	h.until("the start of a session", func() bool {
		if m, ok := h.find(id, wire.Ended); ok {
			h.t.Fatalf("ended early: %s", m.D)
		}
		_, ok := h.find(id, wire.Started)
		return ok
	})
}

func (h *house) ended(id int64) wire.EndedMsg {
	h.t.Helper()
	var e wire.EndedMsg
	h.until("the end of a session", func() bool {
		m, ok := h.find(id, wire.Ended)
		_ = json.Unmarshal(m.D, &e)
		return ok
	})
	return e
}

func (h *house) finish(id int64) wire.EndedMsg {
	h.t.Helper()
	h.send(wire.Pack(wire.Stop, id, 0, wire.EndedMsg{Status: "done"}))
	return h.ended(id)
}

func (h *house) events(id int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var b strings.Builder
	for _, m := range h.msgs {
		if m.S == id && m.T == wire.Events {
			var es []wire.Event
			_ = json.Unmarshal(m.D, &es)
			for _, e := range es {
				b.WriteString(e.Kind + "|" + e.Text + "|" + e.Detail + "\n")
			}
		}
	}
	return b.String()
}

// program is a client of the DevTools protocol, as an automation program would be.
type program struct {
	h    *house
	s, c int64
	id   int
	page string
}

func (h *house) program(s, c int64) *program {
	h.send(wire.Pack(wire.Open, s, c, nil))
	return &program{h: h, s: s, c: c}
}

type reply struct {
	Result map[string]any
	Error  *struct{ Message string }
}

func (p *program) raw(s string) {
	p.h.send(wire.Msg{T: wire.Command, S: p.s, C: p.c, D: json.RawMessage(s)})
}

func (p *program) post(sess, method string, params any) int {
	p.id++
	b, _ := json.Marshal(map[string]any{"id": p.id, "method": method, "params": params, "sessionId": sess})
	if sess == "" {
		b, _ = json.Marshal(map[string]any{"id": p.id, "method": method, "params": params})
	}
	p.raw(string(b))
	return p.id
}

func (p *program) answer(id int) reply {
	p.h.t.Helper()
	var out reply
	p.h.until(fmt.Sprintf("answer %d", id), func() bool { r, ok := p.look(id); out = r; return ok })
	return out
}

func (p *program) look(id int) (reply, bool) {
	p.h.mu.Lock()
	defer p.h.mu.Unlock()
	for _, m := range p.h.msgs {
		if m.T == wire.Answer && m.S == p.s && m.C == p.c {
			var r struct {
				ID *int
				reply
			}
			var x struct {
				ID     *int
				Result map[string]any
				Error  *struct{ Message string }
			}
			_ = json.Unmarshal(m.D, &x)
			if x.ID != nil && *x.ID == id {
				r.Result, r.Error = x.Result, x.Error
				return r.reply, true
			}
		}
	}
	return reply{}, false
}

func (p *program) ask(sess, method string, params any) reply {
	p.h.t.Helper()
	return p.answer(p.post(sess, method, params))
}

func (p *program) must(sess, method string, params any) map[string]any {
	p.h.t.Helper()
	r := p.ask(sess, method, params)
	if r.Error != nil {
		p.h.t.Fatalf("%s: %s", method, r.Error.Message)
	}
	return r.Result
}

// open makes a page and goes there.
func (p *program) open(url string) string {
	p.h.t.Helper()
	t := p.must("", "Target.createTarget", map[string]any{"url": "about:blank"})
	a := p.must("", "Target.attachToTarget", map[string]any{"targetId": t["targetId"], "flatten": true})
	p.page = a["sessionId"].(string)
	p.must(p.page, "Page.enable", nil)
	p.must(p.page, "Page.navigate", map[string]any{"url": url})
	return p.page
}

func (p *program) eval(expr string) any {
	p.h.t.Helper()
	r := p.must(p.page, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true})
	if x, bad := r["exceptionDetails"]; bad {
		b, _ := json.Marshal(x)
		return "THROWN " + string(b)
	}
	return r["result"].(map[string]any)["value"]
}

func (p *program) wait(expr string) {
	p.h.t.Helper()
	p.h.until(expr, func() bool { v, _ := p.eval(expr).(bool); return v })
}

func (h *house) page(path, body string) {
	h.mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	})
}

func (h *house) hit(k string) int { h.mu.Lock(); defer h.mu.Unlock(); return h.hits[k] }

func TestSessionFromStartToEnd(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>Shop</title><h1>Lamps</h1><script>console.log("price list", "token=abcdefgh12345678")</script>`)
	id := h.begin(wire.StartMsg{Record: true, Language: "de-DE", Zone: "Asia/Dhaka"})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/?code=4711abcd")
	p.wait(`document.title=="Shop"`)
	if v := p.eval(`[navigator.language, Intl.DateTimeFormat().resolvedOptions().timeZone, innerWidth, innerHeight, navigator.webdriver].join()`); v != "de-DE,Asia/Dhaka,1000,700,true" {
		t.Errorf("the settings did not arrive: %v", v)
	}
	ua := h.seen["/"].Get("User-Agent")
	if !strings.Contains(ua, "HeadlessChrome/") || !strings.Contains(ua, "Cabstand/1.0 (+https://robot.test/robot)") {
		t.Errorf("the browser does not say who it is: %s", ua)
	}
	h.until("a picture", func() bool { _, ok := h.find(id, wire.Frame); return ok })
	h.until("the lines", func() bool { return strings.Contains(h.events(id), "console|") })
	e := h.finish(id)
	ev := h.events(id)
	if e.Status != "done" || e.Requests == 0 || !strings.Contains(ev, "200 GET http://shop.test/?code=[hidden]") || strings.Contains(ev, "4711abcd") || strings.Contains(ev, "abcdefgh12345678") {
		t.Errorf("recording: %+v\n%s", e, ev)
	}
}

func TestPrivateAddressesStayClosed(t *testing.T) {
	h := newHouse(t, nil)
	port := h.inner.URL[strings.LastIndexByte(h.inner.URL, ':')+1:]
	h.mux.HandleFunc("/jump", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.URL.Query().Get("to")+"/", http.StatusFound)
	})
	h.page("/worker.js", "")
	h.mux.HandleFunc("/w.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = io.WriteString(w, `fetch("http://127.0.0.1:`+port+`/w",{mode:"no-cors"}).then(()=>postMessage("open"),()=>postMessage("closed"))`)
	})
	h.page("/", `<title>x</title><body></body>`)
	id := h.begin(wire.StartMsg{})
	h.started(id)
	p := h.program(id, 1)
	hosts := []string{"127.0.0.1", "localhost", "0.0.0.0", "2130706433", "0x7f.1", "[::1]", "[::ffff:127.0.0.1]", "evil.test", "mixed.test", "six.test", "mapped.test", "foo.localhost", "169.254.169.254", "10.0.0.1"}
	for _, x := range hosts { // through the protocol
		p.open("http://" + x + ":" + port + "/")
	}
	p.open("http://shop.test/")
	p.wait(`document.title=="x"`)
	for _, x := range hosts { // from the page itself
		if v := p.eval(`fetch("http://` + x + `:` + port + `/",{mode:"no-cors"}).then(r=>"open "+r.type, ()=>"closed")`); v != "closed" && v != "open opaque" {
			t.Errorf("%s: %v", x, v)
		}
		p.eval(`new Promise(d=>{const f=document.createElement("iframe");f.onload=f.onerror=()=>d(1);setTimeout(d,1500);f.src="http://` + x + `:` + port + `/f";document.body.append(f)})`)
	}
	for _, x := range []string{"127.0.0.1:" + port, "evil.test:" + port, "[::1]:" + port} {
		p.eval(`fetch("/jump?to=` + x + `",{mode:"no-cors"}).catch(()=>0)`)
		p.eval(`new Promise(d=>{const s=new WebSocket("ws://` + x + `/s");s.onopen=s.onerror=()=>d(1)})`)
		p.eval(`navigator.sendBeacon("http://` + x + `/b","1")`)
	}
	if v := p.eval(`new Promise(d=>{new Worker("/w.js").onmessage=e=>d(e.data)})`); v != "closed" && v != "open" {
		t.Errorf("worker: %v", v)
	}
	// a name that is public when it is checked and private a moment later
	h.mu.Lock()
	h.names["turn.test"] = []string{"93.184.216.40"}
	h.mu.Unlock()
	h.page("/turn", "public")
	p.eval(`fetch("http://turn.test:` + port + `/turn",{mode:"no-cors"}).catch(()=>0)`)
	h.mu.Lock()
	h.names["turn.test"] = []string{"127.0.0.1"}
	h.mu.Unlock()
	p.eval(`fetch("http://turn.test:` + port + `/again",{mode:"no-cors"}).catch(()=>0)`)
	if n := h.hit("INNER"); n != 0 {
		t.Errorf("the private network was reached %d times", n)
	}
	for _, d := range h.dials {
		if !strings.HasPrefix(d, "93.184.216.") {
			t.Errorf("a connection to %s was tried", d)
		}
	}
	h.until("a note", func() bool {
		return strings.Contains(h.events(id), "blocked|evil.test|the name leads to a private address")
	})
}

func TestNoWayAroundTheGate(t *testing.T) {
	h := newHouse(t, nil)
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	got := make(chan int, 8)
	go func() {
		b := make([]byte, 2000)
		for {
			n, _, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			got <- n
		}
	}()
	h.page("/", `<title>x</title>`)
	id := h.begin(wire.StartMsg{})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.wait(`document.title=="x"`)
	at := udp.LocalAddr().String()
	p.eval(`(async()=>{const c=new RTCPeerConnection({iceServers:[{urls:"stun:` + at + `"},{urls:"turn:` + at + `",username:"a",credential:"b"}]});c.createDataChannel("x");await c.setLocalDescription(await c.createOffer());await new Promise(d=>setTimeout(d,2500));return 1})()`)
	p.eval(`(async()=>{try{const t=new WebTransport("https://` + at + `/");await Promise.race([t.ready,new Promise(d=>setTimeout(d,1500))])}catch{}return 1})()`)
	// a context with a way out of its own
	c := p.must("", "Target.createBrowserContext", map[string]any{"proxyServer": "direct://", "proxyBypassList": "*"})
	x := p.must("", "Target.createTarget", map[string]any{"url": h.inner.URL, "browserContextId": c["browserContextId"]})
	_ = x
	time.Sleep(700 * time.Millisecond)
	select {
	case n := <-got:
		t.Errorf("%d bytes left the browser beside the gate", n)
	default:
	}
	if h.hit("INNER") != 0 {
		t.Error("a context of its own reached the private network")
	}
}

func TestSitesOfASession(t *testing.T) {
	h := newHouse(t, func(c *Config) { c.Private = []guard.Site{{Name: "intranet.test"}} })
	h.names["intranet.test"] = []string{"127.0.0.1"}
	h.page("/", `<title>x</title>`)
	id := h.begin(wire.StartMsg{Sites: []string{"shop.test", "*.shop.test", "evil.test"}, Closed: []string{"cdn.shop.test"}})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.wait(`document.title=="x"`)
	for _, u := range []string{"http://other.test/", "http://cdn.shop.test/", "http://intranet.test/", "http://evil.test/"} {
		p.eval(`fetch("` + u + `",{mode:"no-cors"}).catch(()=>0)`)
	}
	if h.hit("other.test/")+h.hit("cdn.shop.test/")+h.hit("intranet.test/")+h.hit("evil.test/") != 0 {
		t.Errorf("sites outside of the list were reached: %v", h.hits)
	}
	// what the owner of the machine opened can be reached, by exactly this name
	h.names["intranet.test"] = []string{"93.184.216.50"}
	id = h.begin(wire.StartMsg{})
	h.started(id)
	p = h.program(id, 2)
	p.open("http://intranet.test/")
	p.wait(`document.title=="x"`)
}
