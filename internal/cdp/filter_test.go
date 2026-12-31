package cdp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func filter() *Filter {
	return &Filter{Agent: "Mozilla/5.0 Cabstand/1.0 (+https://x/robot)", Mark: "Cabstand/1.0 (+https://x/robot)", File: func(n string) (string, error) {
		if n == "list.csv" {
			return "/in/list.csv", nil
		}
		return "", errors.New("no")
	}, MostPages: 20, Pages: func() int { return 1 }}
}

func TestCommands(t *testing.T) {
	no := []struct{ method, params string }{
		{"Page.navigate", `{"url":"file:///etc/passwd"}`}, {"Page.navigate", `{"url":"chrome://settings"}`}, {"Page.navigate", `{"url":"view-source:https://a.example"}`}, {"Page.navigate", `{"url":" FILE:///x"}`}, {"Target.createTarget", `{"url":"chrome://version"}`},
		{"Browser.getBrowserCommandLine", `{}`}, {"Browser.crash", `{}`}, {"Target.exposeDevToolsProtocol", `{}`}, {"SystemInfo.getInfo", `{}`}, {"Tracing.start", `{}`}, {"Page.addCompilationCache", `{}`}, {"Storage.getCookies", `{}`}, {"Extensions.loadUnpacked", `{"path":"/"}`}, {"NoSuch.command", `{}`}, {"page.navigate", `{"url":"https://a.example"}`},
		{"DOM.setFileInputFiles", `{"files":["/etc/passwd"]}`},
	}
	for _, c := range no {
		p := map[string]any{}
		_ = json.Unmarshal([]byte(c.params), &p)
		f := filter()
		f.Profile = true
		if v, _ := f.check(c.method, p); v != refuse {
			t.Errorf("%s %s was let through (%v)", c.method, c.params, v)
		}
	}
	p := map[string]any{"userAgent": "Mozilla/5.0 plain"}
	filter().check("Network.setUserAgentOverride", p)
	if s, _ := p["userAgent"].(string); !strings.Contains(s, "Cabstand") {
		t.Error("the name of the robot is gone:", p)
	}
	p = map[string]any{"proxyServer": "http://10.0.0.1:3128", "proxyBypassList": "*"}
	if v, _ := filter().check("Target.createBrowserContext", p); v != refuse && (p["proxyServer"] != nil || p["proxyBypassList"] != nil) {
		t.Error("a program chose its own proxy:", p)
	}
}

// Whatever a program writes, the browser only gets commands from the list, in a form the filter has seen.
func FuzzFrom(f *testing.F) {
	for _, s := range []string{`{"id":1,"method":"Page.navigate","params":{"url":"https://a.example"}}`, `{"id":1,"method":"Page.navigate","params":{"url":"https://a.example","url":"file:///x"}}`, `{"id":1,"method":"Page.enable","Method":"Browser.crash"}`, `{"id":1.5,"method":"x"}`, `[]`, `{"id":1,"method":"DOM.setFileInputFiles","params":{"files":["/etc/passwd"]}}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		m := NewMux(func(b []byte) error {
			var p struct {
				Method string
				Params map[string]any
			}
			if err := json.Unmarshal(b, &p); err != nil {
				t.Fatalf("not readable: %q", b)
			}
			if !allowed[p.Method] {
				t.Fatalf("%q reached the browser", p.Method)
			}
			if u, ok := p.Params["url"].(string); ok && p.Method == "Page.navigate" && u != "" && !strings.HasPrefix(strings.ToLower(u), "http") && !strings.HasPrefix(u, "data:") && !strings.HasPrefix(u, "blob:") && !strings.HasPrefix(u, "about:") {
				t.Fatalf("%q would be opened", u)
			}
			if strings.Contains(string(b), "/etc/passwd") && p.Method == "DOM.setFileInputFiles" {
				t.Fatalf("a file of the machine: %s", b)
			}
			return nil
		})
		m.Filter = filter()
		m.clients[1] = &client{root: "R", kids: map[string]bool{}, send: func([]byte) {}}
		m.From(1, []byte(s))
	})
}
