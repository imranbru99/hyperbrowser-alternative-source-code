package stand

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

func TestCommandsThatAreRefused(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>x</title><input type=file id=f>`)
	id := h.begin(wire.StartMsg{})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.wait(`document.title=="x"`)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("of the machine"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := p.must(p.page, "DOM.getDocument", nil)
	n := p.must(p.page, "DOM.querySelector", map[string]any{"nodeId": doc["root"].(map[string]any)["nodeId"], "selector": "#f"})
	for _, c := range []struct {
		sess, method string
		params       any
	}{
		{p.page, "Page.navigate", map[string]any{"url": "file:///etc/passwd"}},
		{p.page, "Page.navigate", map[string]any{"url": " \tFILE:///etc/passwd"}},
		{p.page, "Page.navigate", map[string]any{"url": "fi\nle:///etc/passwd"}},
		{p.page, "Page.navigate", map[string]any{"url": "chrome://version"}},
		{p.page, "Page.navigate", map[string]any{"url": "about:version"}},
		{p.page, "Page.navigate", map[string]any{"url": "view-source:http://shop.test/"}},
		{p.page, "Page.navigate", map[string]any{"url": "devtools://devtools/bundled/inspector.html"}},
		{"", "Target.createTarget", map[string]any{"url": "file:///etc/passwd"}},
		{p.page, "Network.loadNetworkResource", map[string]any{"url": "file:///etc/passwd", "options": map[string]any{"disableCache": true, "includeCredentials": false}}},
		{p.page, "DOM.setFileInputFiles", map[string]any{"files": []string{secret}, "nodeId": n["nodeId"]}},
		{p.page, "DOM.getFileInfo", map[string]any{"objectId": "1"}},
		{"", "Target.exposeDevToolsProtocol", map[string]any{"targetId": "x"}},
		{"", "Target.sendMessageToTarget", map[string]any{"message": "{}"}},
		{"", "Target.setRemoteLocations", map[string]any{"locations": []any{}}},
		{"", "Browser.getBrowserCommandLine", nil}, {"", "Browser.crash", nil}, {"", "SystemInfo.getProcessInfo", nil}, {"", "Extensions.loadUnpacked", map[string]any{"path": "/"}},
		{"", "Tracing.start", nil}, {"", "Security.setIgnoreCertificateErrors", map[string]any{"ignore": true}}, {p.page, "Page.crash", nil}, {"", "Something.new", nil}, {p.page, "Emulation.setAutomationOverride", map[string]any{"enabled": false}},
	} {
		if r := p.ask(c.sess, c.method, c.params); r.Error == nil {
			t.Errorf("%s was carried out: %v", c.method, r.Result)
		}
	}
	// a message that says two things: what was checked is what is sent
	p.raw(`{"id":900,"sessionId":"` + p.page + `","method":"Browser.getVersion","Method":"Page.navigate","params":{"url":"http://shop.test/","Url":"file:///etc/passwd","url":"chrome://version"}}`)
	if r := p.answer(900); r.Error == nil {
		t.Errorf("the doubled message was carried out: %v", r.Result)
	}
	// a page cannot do it either
	p.must(p.page, "Runtime.evaluate", map[string]any{"expression": `try{location.href="file:///etc/passwd"}catch{};window.open("chrome://version");window.open("view-source:http://shop.test/")`, "userGesture": true})
	time.Sleep(500 * time.Millisecond)
	ts := p.must("", "Target.getTargets", nil)
	b, _ := json.Marshal(ts)
	if s := string(b); strings.Contains(s, "file:") || strings.Contains(s, "chrome://version") || strings.Contains(s, "view-source") {
		t.Errorf("open pages: %s", s)
	}
	// the name cannot be taken off
	p.must(p.page, "Emulation.setUserAgentOverride", map[string]any{"userAgent": "Mozilla/5.0 (iPhone)"})
	p.must(p.page, "Network.enable", nil)
	p.must(p.page, "Network.setExtraHTTPHeaders", map[string]any{"headers": map[string]any{"User-Agent": "nobody", "X-Forwarded-For": "1.2.3.4", "X-Test": "yes"}})
	h.page("/who", "x")
	p.eval(`fetch("/who").then(()=>1)`)
	g := h.seen["/who"]
	if !strings.Contains(g.Get("User-Agent"), "iPhone") || !strings.Contains(g.Get("User-Agent"), "Cabstand/1.0") || g.Get("X-Forwarded-For") != "" || g.Get("X-Test") != "yes" {
		t.Errorf("headers: %v", g)
	}
	// a file that was handed over can be used
	h.send(wire.Pack(wire.File, id, 0, wire.FileMsg{Name: "../../list.csv", Data: []byte("a;b")}))
	h.until("the file", func() bool {
		return strings.Contains(h.events(id), "“list.csv”") || strings.Contains(h.events(id), "list.csv")
	})
	p.must(p.page, "DOM.setFileInputFiles", map[string]any{"files": []string{"list.csv"}, "nodeId": n["nodeId"]})
	if v := p.eval(`document.querySelector("#f").files[0].text()`); v != "a;b" {
		t.Errorf("file: %v", v)
	}
}

func TestProgramsStayApart(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>x</title>`)
	id := h.begin(wire.StartMsg{})
	h.started(id)
	a, b := h.program(id, 1), h.program(id, 2)
	a.open("http://shop.test/")
	a.must(a.page, "Runtime.enable", nil)
	if r := b.ask(a.page, "Runtime.evaluate", map[string]any{"expression": "1"}); r.Error == nil {
		t.Error("a program used the connection of another one")
	}
	if r := b.ask("", "Target.detachFromTarget", map[string]any{"sessionId": a.page}); r.Error == nil {
		t.Error("a program cut the connection of another one")
	}
	if v := a.eval("1+1"); v != 2.0 {
		t.Errorf("after that: %v", v)
	}
	n := 0
	h.mu.Lock()
	for _, m := range h.msgs {
		if m.T == wire.Answer && m.C == 2 && strings.Contains(string(m.D), "executionContextCreated") {
			n++
		}
	}
	h.mu.Unlock()
	if n > 0 {
		t.Error("a program received news of another one")
	}
	// two sessions are two browsers
	other := h.begin(wire.StartMsg{})
	h.started(other)
	c := h.program(other, 3)
	a.eval(`document.cookie="who=a"`)
	c.open("http://shop.test/")
	if v := c.eval("document.cookie"); v != "" {
		t.Errorf("a cookie went over to another session: %v", v)
	}
	a.must("", "Browser.close", nil)
	if e := h.ended(id); e.Status != "done" {
		t.Errorf("closed by the program: %+v", e)
	}
	if v := c.eval("1"); v != 1.0 {
		t.Error("the other browser was closed too")
	}
}

func TestDownloads(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>x</title>`)
	h.mux.HandleFunc("/list", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="../../=list.csv"`)
		_, _ = io.WriteString(w, "a;b;c")
	})
	h.mux.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="huge.bin"`)
		b := make([]byte, 64<<10)
		for r.Context().Err() == nil {
			if _, err := w.Write(b); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	id := h.begin(wire.StartMsg{Downloads: true})
	h.started(id)
	p := h.program(id, 1)
	c := p.must("", "Target.createBrowserContext", nil) // also in a context of its own
	for _, bc := range []any{nil, c["browserContextId"]} {
		q := map[string]any{"url": "about:blank"}
		if bc != nil {
			q["browserContextId"] = bc
		}
		x := p.must("", "Target.createTarget", q)
		time.Sleep(200 * time.Millisecond)
		p.page = p.must("", "Target.attachToTarget", map[string]any{"targetId": x["targetId"]})["sessionId"].(string)
		p.must(p.page, "Browser.setDownloadBehavior", map[string]any{"behavior": "allow", "downloadPath": "/tmp"})
		p.ask(p.page, "Page.navigate", map[string]any{"url": "http://shop.test/list"})
	}
	n := 0
	h.until("two files", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		n = 0
		for _, m := range h.msgs {
			if m.T == wire.Download {
				var f wire.FileMsg
				_ = json.Unmarshal(m.D, &f)
				if string(f.Data) != "a;b;c" || strings.ContainsAny(f.Name, "/\\") {
					t.Fatalf("file %q %q", f.Name, f.Data)
				}
				n++
			}
		}
		return n == 2
	})
	p.ask(p.page, "Page.navigate", map[string]any{"url": "http://shop.test/huge"})
	h.until("the refusal of the huge file", func() bool { return strings.Contains(h.events(id), "huge.bin is larger") })
	h.finish(id)
	id = h.begin(wire.StartMsg{})
	h.started(id)
	p = h.program(id, 2)
	p.open("http://shop.test/")
	p.ask(p.page, "Page.navigate", map[string]any{"url": "http://shop.test/list"})
	h.until("the refusal", func() bool { return strings.Contains(h.events(id), "download|A download was refused") })
}

func TestPagesThatMisbehave(t *testing.T) {
	h := newHouse(t, func(c *Config) { c.MemoryMB = 900 })
	h.page("/", `<title>x</title>`)
	h.page("/loop", `<title>loop</title><script>setTimeout(()=>{for(;;);},300)</script>`)
	h.page("/alert", `<title>a</title><script>alert("password=hunter22 is wrong");document.title="after"</script>`)
	id := h.begin(wire.StartMsg{Seconds: 6})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/loop")
	at := time.Now()
	if e := h.ended(id); e.Status != "expired" || time.Since(at) > 12*time.Second {
		t.Errorf("a page that never finishes: %+v after %v", e, time.Since(at))
	}
	id = h.begin(wire.StartMsg{})
	h.started(id)
	p = h.program(id, 2)
	p.open("http://shop.test/")
	ok := 0
	for range 100 {
		if p.ask("", "Target.createTarget", map[string]any{"url": "http://shop.test/"}).Error == nil {
			ok++
		}
	}
	p.must(p.page, "Runtime.evaluate", map[string]any{"expression": `for(let i=0;i<100;i++)window.open("/?"+i)`, "userGesture": true})
	time.Sleep(time.Second)
	ts := p.must("", "Target.getTargets", nil)["targetInfos"].([]any)
	open := 0
	for _, x := range ts {
		if x.(map[string]any)["type"] == "page" {
			open++
		}
	}
	if ok >= wire.MostPages || open > wire.MostPages {
		t.Errorf("%d pages were made, %d are open: %v", ok, open, ts)
	}
	h.finish(id)
	id = h.begin(wire.StartMsg{})
	h.started(id)
	p = h.program(id, 3)
	p.open("http://shop.test/")
	p.post(p.page, "Runtime.evaluate", map[string]any{"expression": `window.k=[];setInterval(()=>{for(let i=0;i<4;i++){const b=new Uint8Array(16<<20);b.fill(7);k.push(b)}},30)`})
	if e := h.ended(id); e.Status != "failed" || !strings.Contains(e.Why, "memory") && !strings.Contains(e.Why, "crash") {
		t.Errorf("a page that eats memory: %+v", e)
	}
	id = h.begin(wire.StartMsg{Call: &wire.Call{URL: "http://shop.test/alert", Want: []string{"text"}, Seconds: 15}})
	r := h.result(id)
	if r.Verdict != "done" || r.Title != "after" {
		t.Errorf("a page with a window: %+v", r)
	}
	if e := h.events(id); !strings.Contains(e, "dialog|") || strings.Contains(e, "hunter22") {
		t.Errorf("events: %s", e)
	}
}

func (h *house) result(id int64) wire.ResultMsg {
	h.t.Helper()
	var r wire.ResultMsg
	h.until("a result", func() bool {
		m, ok := h.find(id, wire.Result)
		_ = json.Unmarshal(m.D, &r)
		return ok
	})
	h.ended(id)
	return r
}

func TestBrowserThatDies(t *testing.T) {
	h := newHouse(t, nil)
	id := h.begin(wire.StartMsg{})
	h.started(id)
	h.st.mu.Lock()
	pid := h.st.runs[id].chrome.cmd.Process.Pid
	h.st.mu.Unlock()
	if len(members(pid)) < 3 {
		t.Fatalf("the browser has only %v", members(pid))
	}
	if memory(pid) < 20 {
		t.Errorf("memory %d", memory(pid))
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if e := h.ended(id); e.Status != "failed" || !strings.Contains(e.Why, "by itself") {
		t.Errorf("%+v", e)
	}
	h.until("the end of all parts", func() bool { return len(members(pid)) == 0 })
}

func TestLineThatBreaks(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>x</title>`)
	a, b := h.begin(wire.StartMsg{}), h.begin(wire.StartMsg{})
	h.started(a)
	h.started(b)
	p := h.program(a, 1)
	p.open("http://shop.test/")
	p.eval(`window.mark=7`)
	h.mu.Lock()
	h.keep = []int64{a}
	c := h.line
	h.line = nil
	h.mu.Unlock()
	_ = c.Close(websocket.StatusGoingAway, "")
	h.until("the line again", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.line != nil })
	if e := h.ended(b); !strings.Contains(e.Why, "no longer knew") {
		t.Errorf("%+v", e)
	}
	q := h.program(a, 2)
	ts := q.must("", "Target.getTargets", nil)["targetInfos"].([]any)
	for _, x := range ts {
		if m := x.(map[string]any); m["url"] == "http://shop.test/" {
			q.page = q.must("", "Target.attachToTarget", map[string]any{"targetId": m["targetId"]})["sessionId"].(string)
		}
	}
	if v := q.eval("window.mark"); v != 7.0 {
		t.Errorf("the page did not survive a short break: %v", v)
	}
}

func TestLineThatStaysAway(t *testing.T) {
	h := newHouse(t, func(c *Config) { c.Patience = 300 * time.Millisecond })
	id := h.begin(wire.StartMsg{})
	h.started(id)
	h.st.mu.Lock()
	pid := h.st.runs[id].chrome.cmd.Process.Pid
	h.st.cfg.Server = "http://127.0.0.1:1"
	h.st.mu.Unlock()
	h.mu.Lock()
	c := h.line
	h.mu.Unlock()
	_ = c.CloseNow()
	h.until("the end of the browser", func() bool { return len(members(pid)) == 0 })
}

func TestProfiles(t *testing.T) {
	h := newHouse(t, nil)
	h.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("sid"); err != nil {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "s-e-c-r-e-t", Path: "/", HttpOnly: true, MaxAge: 9999})
			http.SetCookie(w, &http.Cookie{Name: "wide", Value: "1", Domain: "shop.test"})
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, "<title>%s</title>", r.Header.Get("Cookie"))
	})
	sites := []string{"shop.test", "other.test"}
	id := h.begin(wire.StartMsg{Profile: true, Sites: sites, JarSites: sites[:1]})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.must(p.page, "Page.navigate", map[string]any{"url": "http://other.test/"})
	for _, m := range []string{"Network.getCookies", "Network.getAllCookies", "Storage.getCookies"} {
		if r := p.ask(p.page, m, nil); r.Error == nil {
			t.Errorf("%s showed the cookies of a profile", m)
		}
	}
	p.must(p.page, "Network.enable", nil)
	p.must(p.page, "Page.navigate", map[string]any{"url": "http://shop.test/again"})
	time.Sleep(500 * time.Millisecond)
	h.mu.Lock()
	for _, m := range h.msgs {
		if m.T == wire.Answer && strings.Contains(string(m.D), "ExtraInfo") && strings.Contains(string(m.D), "s-e-c-r-e-t") {
			t.Errorf("news with the cookie: %s", m.D)
		}
	}
	h.mu.Unlock()
	e := h.finish(id)
	if !e.JarOK || len(e.Jar) != 2 {
		t.Fatalf("jar: %+v", e)
	}
	for _, c := range e.Jar {
		if strings.Contains(c.Domain, "other") {
			t.Errorf("a cookie of a foreign site was kept: %+v", c)
		}
	}
	id = h.begin(wire.StartMsg{Profile: true, Sites: sites, JarSites: sites[:1], Jar: e.Jar})
	h.started(id)
	p = h.program(id, 2)
	p.open("http://shop.test/")
	h.until("the sign-in", func() bool {
		s, _ := p.eval("document.title").(string)
		return strings.Contains(s, "sid=s-e-c-r-e-t") && strings.Contains(s, "wide=1")
	})
}

func TestPersonTakesOver(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>Sign in</title><style>*{margin:0}input{display:block;width:300px;height:40px}</style><form action="/in" method="post"><input name="password" type="password"><input name="q"><button style="width:300px;height:40px">Go</button></form>`)
	h.page("/in", `<title>inside</title>`)
	id := h.begin(wire.StartMsg{Record: true})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.must(p.page, "Network.enable", nil)
	p.wait(`document.title=="Sign in"`)
	h.send(wire.Pack(wire.Input, id, 0, wire.InputMsg{Kind: "type", Text: "too early"}))
	h.send(wire.Pack(wire.Hold, id, 0, wire.HoldMsg{On: true}))
	h.until("the change", func() bool { return strings.Contains(h.events(id), "A person took over") })
	h.mu.Lock()
	n := 0
	for _, m := range h.msgs {
		if m.T == wire.Frame {
			n++
		}
	}
	h.mu.Unlock()
	late := p.post(p.page, "Runtime.evaluate", map[string]any{"expression": `document.querySelector("input")?.value+"|"+document.title`})
	for _, i := range []wire.InputMsg{{Kind: "click", X: 20, Y: 20}, {Kind: "type", Text: "hunter-two"}} {
		h.send(wire.Pack(wire.Input, id, 0, i))
	}
	h.until("the typing", func() bool { return strings.Contains(h.events(id), "Typed 10 characters") })
	time.Sleep(1300 * time.Millisecond)
	if _, ok := p.look(late); ok {
		t.Error("the program could read the page while a person had it")
	}
	h.send(wire.Pack(wire.Input, id, 0, wire.InputMsg{Kind: "key", Text: "Enter"}))
	h.until("the sign-in", func() bool { return h.hit("shop.test/in") == 1 })
	h.mu.Lock()
	k := 0
	for _, m := range h.msgs {
		if m.T == wire.Frame {
			k++
		}
		if strings.Contains(string(m.D), "hunter-two") {
			t.Errorf("the password went out: %s %.300s", m.T, m.D)
		}
	}
	h.mu.Unlock()
	if k > n+1 {
		t.Errorf("%d pictures were kept while a person signed in", k-n)
	}
	time.Sleep(300 * time.Millisecond)
	h.send(wire.Pack(wire.Hold, id, 0, wire.HoldMsg{}))
	if r := p.answer(late); r.Result["result"].(map[string]any)["value"] != "undefined|inside" {
		t.Errorf("afterwards: %v", r)
	}
}

func TestCalls(t *testing.T) {
	h := newHouse(t, nil)
	h.mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "User-agent: *\nDisallow: /private\nCrawl-delay: 3\nSitemap: http://shop.test/map.xml\n")
	})
	h.page("/map.xml", `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>http://shop.test/lamps</loc></url><url><loc>http://shop.test/private/x</loc></url></urlset>`)
	h.page("/lamps", `<html lang="en"><title>Lamps</title><h1>Lamps</h1><ul id=l></ul><a href="/one">One</a><script>setTimeout(()=>{l.innerHTML='<li class=p data-id=7>Oak lamp <b>12 €</b></li><li class=p>Tin lamp</li>'},400)</script>`)
	h.page("/private", `no`)
	h.page("/human", `<title>Wait</title><p>Verify you are human</p><div class="cf-turnstile"></div>`)
	h.page("/login", `<title>In</title><form><input type="password"></form>`)
	h.mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Query().Get("u"), 302) })
	h.mux.HandleFunc("/pdf", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = io.WriteString(w, "PK")
	})
	do := func(c wire.Call) wire.ResultMsg {
		c.Seconds = 10
		return h.result(h.begin(wire.StartMsg{Call: &c}))
	}
	r := do(wire.Call{URL: "http://shop.test/lamps", Want: []string{"text", "markdown", "html", "links", "picture", "pdf"}, WaitFor: ".p", Fields: map[string]string{"name": ".p", "id": ".p@data-id", "all": ".p[]", "none": ".zzz", "link": "a@href"}})
	if r.Verdict != "done" || r.Status != 200 || r.Title != "Lamps" || r.Lang != "en" || r.Delay != 3 || !strings.Contains(r.MD, "- Oak lamp **12 €**") || !strings.Contains(r.Text, "Tin lamp") || len(r.Picture) < 1000 || !strings.HasPrefix(string(r.PDF), "%PDF") || len(r.Links) != 1 {
		t.Errorf("%+v", r)
	}
	if fmt.Sprint(r.Fields) != "map[all:[Oak lamp 12 € Tin lamp] id:7 link:http://shop.test/one name:Oak lamp 12 € none:<nil>]" || fmt.Sprint(r.Missing) != "[none]" {
		t.Errorf("fields %v %v", r.Fields, r.Missing)
	}
	for u, want := range map[string]string{"http://shop.test/private": "robots", "http://shop.test/to?u=/private": "robots", "http://shop.test/human": "person", "http://shop.test/login": "person", "http://shop.test/pdf": "failed", "http://shop.test/to?u=http://127.0.0.1/": "refused", "http://127.0.0.1/": "refused", "http://evil.test/": "refused", "http://shop.test/lamps#x": "done"} {
		if r := do(wire.Call{URL: u, Want: []string{"text"}}); r.Verdict != want || want != "done" && r.Text != "" {
			t.Errorf("%s: %s, %s %q", u, r.Verdict, r.Why, r.Text)
		}
	}
	if h.hit("shop.test/private") > 1 { // once through the redirect, where the browser follows by itself
		t.Error("a page was opened although robots.txt forbids it")
	}
	if r := do(wire.Call{URL: "http://shop.test/", Sitemap: true}); fmt.Sprint(r.Pages) != "[http://shop.test/lamps http://shop.test/private/x]" {
		t.Errorf("site map: %+v", r)
	}
}

// Chrome asks its maker for the time, for accounts and for search settings. Nothing of that leaves the machine.
func TestChromeKeepsQuiet(t *testing.T) {
	h := newHouse(t, nil)
	h.page("/", `<title>x</title><form method=post>Name <input name=user autocomplete=username> Password <input type=password name=pw> Street <input name=street autocomplete=street-address><button>Go</button></form>`)
	id := h.begin(wire.StartMsg{Sites: []string{"shop.test"}, Seconds: 60})
	h.started(id)
	p := h.program(id, 1)
	p.open("http://shop.test/")
	p.wait(`document.title=="x"`)
	time.Sleep(6 * time.Second)
	if e := h.events(id); strings.Contains(e, "google") || strings.Contains(e, "gstatic") || strings.Contains(e, "off.invalid") {
		t.Error(e)
	}
	h.finish(id)
}
