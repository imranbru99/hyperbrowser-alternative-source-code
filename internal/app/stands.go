package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// line is the connection of one stand.
type line struct {
	id, ws   int64
	capacity int64
	out      chan wire.Msg
	done     chan struct{}
	once     sync.Once
}

func (l *line) cut() { l.once.Do(func() { close(l.done) }) }

// send waits for room on the line, but not on a line that has ended.
func (l *line) send(m wire.Msg) bool {
	select {
	case <-l.done:
		return false
	default:
	}
	select {
	case l.out <- m:
		return true
	case <-l.done:
		return false
	case <-time.After(20 * time.Second):
		l.cut()
		return false
	}
}

func (s *service) lineOf(stand int64) *line { s.mu.Lock(); defer s.mu.Unlock(); return s.lines[stand] }

// tell sends a message to the stand that has a session.
func (s *service) tell(r Row, t string, c int64, v any) bool {
	l := s.lineOf(r.I("stand_id"))
	return l != nil && l.send(wire.Pack(t, r.I("id"), c, v))
}

func reply(w http.ResponseWriter, code int, why string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(Row{"error": why})
}

// lineRoutes is the address stands connect to. They have tokens of their own; keys of the API do not work here.
func (s *service) lineRoutes() {
	s.a.Mux.HandleFunc("GET /api/v1/stand/line", func(w http.ResponseWriter, r *http.Request) {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var st Row
		if strings.HasPrefix(tok, "st_") {
			var err error
			if st, err = s.standBy(tok); err != nil {
				reply(w, 500, "internal error")
				return
			}
		}
		if st == nil {
			if !s.a.Allow("line:"+(&ctx{W: w, R: r, App: s.a}).IP(), 60, time.Minute) {
				reply(w, 429, "too many attempts")
				return
			}
			reply(w, 401, "this machine is not connected, or no longer")
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		c.SetReadLimit(wire.MostMessage)
		s.serve(st, c)
	})
}

func (s *service) standBy(tok string) (Row, error) {
	return s.a.DB.One("SELECT k.* FROM stands k JOIN workspaces w ON w.id=k.workspace_id AND w.status='active' WHERE k.hash=? AND k.status='active'", platform.Hash(tok))
}

func writeMsg(c *websocket.Conn, m wire.Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	x, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	return c.Write(x, websocket.MessageText, b)
}

func (s *service) serve(st Row, c *websocket.Conn) {
	id := st.I("id")
	first, stop := context.WithTimeout(s.bg, 20*time.Second)
	_, b, err := c.Read(first)
	stop()
	var m wire.Msg
	var h wire.HelloMsg
	if err != nil || json.Unmarshal(b, &m) != nil || m.T != wire.Hello || json.Unmarshal(m.D, &h) != nil {
		return
	}
	if h.Version != wire.Version {
		_ = c.Close(websocket.StatusProtocolError, "version")
		return
	}
	l := &line{id: id, ws: st.I("workspace_id"), capacity: int64(min(max(h.Capacity, 1), 100)), out: make(chan wire.Msg, 1024), done: make(chan struct{})}
	defer l.cut()
	open, err := s.a.DB.All("SELECT id FROM rides WHERE stand_id=? AND status IN ('starting','running')", id)
	if err != nil {
		return
	}
	keep, gone := []int64{}, []int64{}
	for _, r := range open {
		if slices.Contains(h.Running, r.I("id")) {
			keep = append(keep, r.I("id"))
		} else {
			gone = append(gone, r.I("id"))
		}
	}
	if writeMsg(c, wire.Pack(wire.Welcome, 0, 0, wire.WelcomeMsg{Name: st.S("name"), Keep: keep})) != nil {
		return
	}
	s.mu.Lock()
	old := s.lines[id]
	s.lines[id] = l
	delete(s.away, id)
	s.mu.Unlock()
	if old != nil { // the same token from a second place: the newer one counts
		old.cut()
	}
	priv := []string{}
	for _, p := range h.Private {
		if len(priv) < 50 {
			priv = append(priv, clean(p, 120))
		}
	}
	_, _ = s.a.DB.Run("UPDATE stands SET capacity=?,chrome=?,system=?,private=?,seen_at=? WHERE id=?", l.capacity, clean(h.Chrome, 40), clean(h.System, 40), strings.Join(priv, "\n"), s.now(), id)
	s.moved(l.ws)
	time.AfterFunc(10*time.Second, func() { // their last word may still be on its way
		for _, r := range gone {
			s.finish(r, wire.EndedMsg{Status: "lost", Why: "The machine no longer had this browser when it came back."})
		}
	})
	defer func() {
		s.mu.Lock()
		if s.lines[id] == l {
			delete(s.lines, id)
			s.away[id] = time.Now()
		}
		s.mu.Unlock()
		s.dropClients(id)
		s.moved(l.ws)
	}()
	s.wake()
	ctx, cancel := context.WithCancel(s.bg)
	defer cancel()
	go func() {
		defer cancel()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-l.done:
				_ = c.Close(websocket.StatusPolicyViolation, "ended")
				return
			case m := <-l.out:
				if writeMsg(c, m) != nil {
					return
				}
			case <-t.C:
				p, stop := context.WithTimeout(ctx, 15*time.Second)
				err := c.Ping(p)
				stop()
				if err != nil {
					return
				}
				_, _ = s.a.DB.Run("UPDATE stands SET seen_at=? WHERE id=?", s.now(), id)
			}
		}
	}()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var m wire.Msg
		if json.Unmarshal(b, &m) != nil {
			return
		}
		if err := s.heard(l, m); err != nil {
			slog.Error("line", "kind", m.T, "err", err)
		}
	}
}

// stands lists the machines of a workspace, with On, the browsers that run (Busy) and the free places (Slots).
func (s *service) stands(ws int64) ([]Row, error) {
	rs, err := s.a.DB.All("SELECT * FROM stands WHERE workspace_id=? AND status='active' ORDER BY name,id", ws)
	if err != nil {
		return nil, err
	}
	busy, err := s.a.DB.All("SELECT id,stand_id,purpose,kind,status,started_at,seconds_max,held_by FROM rides WHERE workspace_id=? AND status IN ('starting','running') ORDER BY id", ws)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		here, slots := []Row{}, []int{}
		for _, b := range busy {
			if b.I("stand_id") == r.I("id") {
				b["gone"] = min(100, max(0, s.now()-b.I("started_at"))*100/max(1, b.I("seconds_max")))
				here = append(here, b)
			}
		}
		for range min(40, max(0, r.I("capacity")-int64(len(here)))) {
			slots = append(slots, 0)
		}
		r["On"], r["Busy"], r["Slots"] = s.lineOf(r.I("id")) != nil, here, slots
	}
	slices.SortStableFunc(rs, func(a, b Row) int { return cmp.Compare(b.I("On"), a.I("On")) }) // those that work come first
	return rs, nil
}

func (s *service) standRoutes() {
	a := s.a
	a.Member("GET /app/machines", "viewer", func(c *ctx) error {
		rs, err := s.stands(c.WSID())
		if err != nil {
			return err
		}
		return c.Render("machines", Row{"Title": "Machines", "Rows": rs})
	})
	a.Member("GET /app/machines/add", "manager", func(c *ctx) error { return c.Render("machineadd", Row{"Title": "Connect a machine"}) })
	a.Member("POST /app/machines", "manager", func(c *ctx) error {
		name := clean(c.F("name"), 60)
		if name == "" {
			return userErr("Give the machine a name.")
		}
		tok := "st_" + platform.Token(24)
		if err := s.tx(func(db store, _ func(func())) error {
			if lim, ok := a.PlanOf(c.WS).Limits["machines"]; ok && lim >= 0 && db.Int("SELECT COUNT(*) FROM stands WHERE workspace_id=? AND status='active'", c.WSID()) >= lim {
				return userErr(fmt.Sprintf("Your plan includes %s. Upgrade to add more.", plural(lim, "machine", "machines")))
			}
			_, err := db.Insert("stands", Row{"workspace_id": c.WSID(), "name": name, "hash": platform.Hash(tok), "user_id": c.UID(), "created_at": s.now()})
			return err
		}); err != nil {
			return err
		}
		c.Audit("machine.add", name)
		return c.Render("machineadd", Row{"Title": "Connect a machine", "Name": name, "Secret": tok, "Server": a.Cfg.BaseURL})
	})
	a.Member("POST /app/machines/{id}/revoke", "manager", func(c *ctx) error {
		st, err := got(a.DB.One("SELECT * FROM stands WHERE id=? AND workspace_id=? AND status='active'", c.ID("id"), c.WSID()))
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE stands SET status='revoked' WHERE id=?", st.I("id")); err != nil {
			return err
		}
		if l := s.lineOf(st.I("id")); l != nil {
			l.cut()
		}
		rs, err := a.DB.All("SELECT id FROM rides WHERE stand_id=? AND ended_at=0", st.I("id"))
		if err != nil {
			return err
		}
		for _, r := range rs {
			s.finish(r.I("id"), wire.EndedMsg{Status: "lost", Why: "The machine was disconnected by a manager."})
		}
		s.calm(c.WSID(), "machine", st.S("id"))
		c.Audit("machine.revoke", st.S("name"))
		return c.Go("/app/machines", "Disconnected. Its token no longer works, and its browsers were closed.")
	})
	a.API("GET /api/v1/machines", "viewer", func(c *ctx) error {
		rs, err := s.stands(c.WSID())
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, Row{"id": r.I("id"), "name": r.S("name"), "connected": r["On"], "capacity": r.I("capacity"), "busy": len(r["Busy"].([]Row)), "chrome": r.S("chrome"), "system": r.S("system")})
		}
		return c.JSON(200, Row{"data": out})
	})
}

// moved tells open pages of a workspace to look again.
func (s *service) moved(ws int64) { s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "moved", Row{}) }

// DemoStand registers this computer as a machine of the demo workspace and returns its token, a new one at each start.
func DemoStand(a *platform.App) (string, error) {
	w, err := a.DB.One("SELECT m.workspace_id AS id,m.user_id FROM members m JOIN users u ON u.id=m.user_id WHERE u.email='owner@demo.test' AND m.role='owner' ORDER BY m.workspace_id LIMIT 1")
	if err != nil || w == nil {
		return "", errors.New("the demo workspace is missing")
	}
	tok := "st_" + platform.Token(24)
	const name = "This computer"
	n, err := a.DB.Changed("UPDATE stands SET hash=?,status='active' WHERE workspace_id=? AND name=?", platform.Hash(tok), w.I("id"), name)
	if err == nil && n == 0 {
		_, err = a.DB.Insert("stands", Row{"workspace_id": w.I("id"), "name": name, "hash": platform.Hash(tok), "user_id": w.I("user_id"), "created_at": platform.Now()})
	}
	return tok, err
}
