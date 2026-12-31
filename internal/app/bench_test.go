package app

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/web"
)

// bench is a server with a clock that the test sets, and machines that are played by the test.
type bench struct {
	t         *testing.T
	s         *service
	srv       *httptest.Server
	mu        sync.Mutex
	at        int64
	ws, owner int64
}

func (b *bench) ok(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) shift(sec int64) { b.mu.Lock(); b.at += sec; b.mu.Unlock() }

func newBench(t *testing.T) *bench {
	t.Helper()
	a, err := platform.New(platform.Config{DataDir: t.TempDir(), BaseURL: "http://localhost:9890", Secret: strings.Repeat("k", 40)}, Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, at: time.Date(2027, 3, 14, 9, 0, 0, 0, time.UTC).Unix()}
	b.s = newService(t.Context(), a)
	b.s.now = func() int64 { b.mu.Lock(); defer b.mu.Unlock(); return b.at }
	b.ok(b.s.prepare())
	go b.s.dispatcher()
	b.ws, b.owner = b.space("one")
	b.srv = httptest.NewServer(a.Handler())
	t.Cleanup(func() { b.srv.CloseClientConnections(); b.srv.Close(); _ = a.DB.Close() })
	return b
}

// space makes a workspace with an owner on the largest plan but one.
func (b *bench) space(name string) (int64, int64) {
	b.t.Helper()
	u, err := b.s.a.CreateUser(name, name+"@demo.test", "a-long-word-2027", "user")
	b.ok(err)
	w, err := b.s.a.CreateWorkspace(name, u)
	b.ok(err)
	_, err = b.s.a.DB.Run("UPDATE workspaces SET plan='large',plan_until=? WHERE id=?", int64(1)<<40, w)
	b.ok(err)
	return w, u
}

func (b *bench) member(ws int64, name, role string) int64 {
	b.t.Helper()
	u, err := b.s.a.CreateUser(name, name+"@demo.test", "a-long-word-2027", "user")
	b.ok(err)
	b.ok(b.s.a.AddMember(ws, u, role))
	return u
}

func (b *bench) key(ws, user int64, role string) (int64, string) {
	b.t.Helper()
	k := "sk_" + platform.Token(24)
	id, err := b.s.a.DB.Insert("api_keys", Row{"workspace_id": ws, "name": role, "prefix": "sk", "hash": platform.Hash(k), "role": role, "created_by": user, "created_at": 1})
	b.ok(err)
	return id, k
}

// box is a machine that is played by the test: it starts what it is told and remembers all messages.
type box struct {
	b    *bench
	id   int64
	c    *websocket.Conn
	mu   sync.Mutex
	got  []wire.Msg
	hand bool // answers only when the test does it
}

func (b *bench) box(ws int64, room int, running ...int64) *box {
	b.t.Helper()
	tok := "st_" + platform.Token(24)
	id, err := b.s.a.DB.Insert("stands", Row{"workspace_id": ws, "name": "box", "hash": platform.Hash(tok), "user_id": 1, "created_at": 1})
	b.ok(err)
	return b.plug(id, tok, room, running...)
}

func (b *bench) plug(id int64, tok string, room int, running ...int64) *box {
	b.t.Helper()
	c, _, err := websocket.Dial(b.t.Context(), "ws"+strings.TrimPrefix(b.srv.URL, "http")+"/api/v1/stand/line", &websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer " + tok}}})
	b.ok(err)
	c.SetReadLimit(-1)
	x := &box{b: b, id: id, c: c}
	x.say(wire.Pack(wire.Hello, 0, 0, wire.HelloMsg{Version: wire.Version, Chrome: "1", System: "test", Capacity: room, Running: running}))
	go func() {
		for {
			_, d, err := c.Read(b.t.Context())
			if err != nil {
				return
			}
			var m wire.Msg
			_ = json.Unmarshal(d, &m)
			x.mu.Lock()
			x.got = append(x.got, m)
			hand := x.hand
			x.mu.Unlock()
			if hand {
				continue
			}
			switch m.T {
			case wire.Start:
				x.say(wire.Pack(wire.Started, m.S, 0, nil))
			case wire.Stop:
				var e wire.EndedMsg
				_ = json.Unmarshal(m.D, &e)
				x.say(wire.Pack(wire.Ended, m.S, 0, e))
			}
		}
	}()
	b.until("the machine is there", func() bool { return b.s.lineOf(id) != nil })
	return x
}

func (x *box) say(m wire.Msg) {
	d, _ := json.Marshal(m)
	_ = x.c.Write(x.b.t.Context(), websocket.MessageText, d)
}

func (x *box) find(t string, s int64) (wire.Msg, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := len(x.got) - 1; i >= 0; i-- {
		if x.got[i].T == t && x.got[i].S == s {
			return x.got[i], true
		}
	}
	return wire.Msg{}, false
}

func (b *bench) until(what string, ok func() bool) {
	b.t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.t.Fatal("never happened: " + what)
}

func (b *bench) ask(ws, user, key int64, w want) (int64, error) {
	var id int64
	err := b.s.tx(func(db store, _ func(func())) (err error) {
		id, _, err = b.s.create(db, ws, user, key, w)
		return err
	})
	b.s.wake()
	return id, err
}

func (b *bench) must(ws, user, key int64, w want) int64 {
	b.t.Helper()
	if w.Purpose == "" {
		w.Purpose = "test"
	}
	id, err := b.ask(ws, user, key, w)
	b.ok(err)
	return id
}

func (b *bench) state(id int64) string {
	r, _ := b.s.a.DB.One("SELECT status FROM rides WHERE id=?", id)
	return r.S("status")
}

func (b *bench) call(ws int64, f fetching) (Row, bool) {
	b.t.Helper()
	var id int64
	var found bool
	b.ok(b.s.tx(func(db store, _ func(func())) (err error) {
		id, found, err = b.s.ask(db, ws, b.owner, 0, f)
		return err
	}))
	b.s.wake()
	c, err := b.s.callOf(ws, id)
	b.ok(err)
	return c, found
}

func (b *bench) count(q string, args ...any) int64 { return b.s.a.DB.Int(q, args...) }
