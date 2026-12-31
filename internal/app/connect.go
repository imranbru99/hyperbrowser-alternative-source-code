package app

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// program is one connected automation program.
type program struct {
	stand int64
	out   chan []byte
	done  chan struct{}
	why   string
	once  sync.Once
	mu    sync.Mutex
	size  int
}

func (p *program) end(why string) {
	p.once.Do(func() { p.why = why; close(p.done) })
}

// give hands over one message. A program that does not read is disconnected and never holds up the others.
func (p *program) give(b []byte) {
	p.mu.Lock()
	p.size += len(b)
	full := p.size > 96<<20
	p.mu.Unlock()
	if !full {
		select {
		case p.out <- b:
			return
		default:
		}
	}
	p.end("The program did not read fast enough.")
}

// connectRoutes is where automation programs connect: with a key and the number of a session, or with its ticket.
func (s *service) connectRoutes() {
	s.a.Mux.HandleFunc("GET /connect/{who}", func(w http.ResponseWriter, r *http.Request) {
		x := &ctx{W: w, R: r, App: s.a}
		who := r.PathValue("who")
		var ride Row
		var err error
		if strings.HasPrefix(who, "ct_") {
			ride, err = s.a.DB.One("SELECT r.* FROM rides r JOIN workspaces w ON w.id=r.workspace_id AND w.status='active' WHERE r.ticket=? AND r.kind='session'", platform.Hash(who))
			if err == nil && ride != nil && !s.mayStill(ride) {
				ride = nil
			}
		} else {
			tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			ride, err = s.rideByKey(tok, x.ID("who"))
		}
		if err != nil {
			reply(w, 500, "internal error")
			return
		}
		if ride == nil || ride.I("ended_at") > 0 {
			if !s.a.Allow("connect:"+x.IP(), 60, time.Minute) {
				reply(w, 429, "too many attempts")
				return
			}
			reply(w, 404, "there is no open session here; it may have ended, or the key belongs to somebody else")
			return
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			reply(w, 426, "connect a program for the DevTools protocol to this address")
			return
		}
		ride, err = s.waitFor(r.Context(), ride.I("id"), time.Minute)
		if err != nil || ride == nil || ride.S("status") != "running" {
			reply(w, 409, "the session has no browser yet, or it has ended")
			return
		}
		v := s.liveOf(ride.I("id"))
		if v == nil {
			reply(w, 409, "the session has ended")
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		c.SetReadLimit(wire.MostCommand)
		p := &program{stand: ride.I("stand_id"), out: make(chan []byte, 8192), done: make(chan struct{})}
		s.mu.Lock()
		s.conns++
		n := s.conns<<16 | time.Now().UnixMilli()&0xffff // not used again after a restart while the browser is still open
		s.mu.Unlock()
		v.mu.Lock()
		if len(v.clients) >= wire.MostClients {
			v.mu.Unlock()
			_ = c.Close(websocket.StatusTryAgainLater, "four programs are connected already")
			return
		}
		v.clients[n], v.had = p, true
		v.mu.Unlock()
		defer func() {
			v.mu.Lock()
			delete(v.clients, n)
			v.empty = time.Now()
			v.mu.Unlock()
			s.tell(ride, wire.Shut, n, nil)
		}()
		if !s.tell(ride, wire.Open, n, nil) {
			_ = c.Close(websocket.StatusTryAgainLater, "the machine is not connected")
			return
		}
		ctx, cancel := context.WithCancel(s.bg)
		defer cancel()
		go func() {
			defer cancel()
			t := time.NewTicker(20 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case b := <-p.out:
					p.mu.Lock()
					p.size -= len(b)
					p.mu.Unlock()
					x, stop := context.WithTimeout(ctx, 30*time.Second)
					err := c.Write(x, websocket.MessageText, b)
					stop()
					if err != nil {
						return
					}
				case <-p.done:
					for range 50 { // answers that are ready still go out
						select {
						case b := <-p.out:
							x, stop := context.WithTimeout(ctx, 2*time.Second)
							_ = c.Write(x, websocket.MessageText, b)
							stop()
							continue
						default:
						}
						break
					}
					_ = c.Close(websocket.StatusNormalClosure, cutTo(p.why, 120))
					return
				case <-t.C:
					x, stop := context.WithTimeout(ctx, 20*time.Second)
					err := c.Ping(x)
					stop()
					if err != nil {
						return
					}
				}
			}
		}()
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			l := s.lineOf(p.stand)
			if l == nil || !validJSON(b) || !l.send(wire.Msg{T: wire.Command, S: ride.I("id"), C: n, D: b}) {
				_ = c.Close(websocket.StatusUnsupportedData, "this message could not be passed on")
				return
			}
		}
	})
}

func cutTo(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// rideByKey finds a session with a key that may use it, in the workspace of the key only.
func (s *service) rideByKey(tok string, id int64) (Row, error) {
	if !strings.HasPrefix(tok, "sk_") {
		return nil, nil
	}
	return s.a.DB.One("SELECT r.* FROM rides r JOIN api_keys k ON k.workspace_id=r.workspace_id AND k.role='editor' JOIN members m ON m.workspace_id=k.workspace_id AND m.user_id=k.created_by AND m.role<>'viewer' JOIN users u ON u.id=k.created_by AND u.status='active' JOIN workspaces w ON w.id=r.workspace_id AND w.status='active' WHERE k.hash=? AND r.id=? AND r.kind='session' AND (r.profile_id=0 OR r.user_id=k.created_by OR EXISTS(SELECT 1 FROM profiles p WHERE p.id=r.profile_id AND (p.shared=1 OR p.user_id=k.created_by)))", platform.Hash(tok), id)
}

// mayStill reports whether the person behind a ticket is still a member who may use browsers, and its key still exists.
func (s *service) mayStill(r Row) bool {
	if k := r.I("key_id"); k > 0 && s.a.DB.Int("SELECT COUNT(*) FROM api_keys WHERE id=?", k) == 0 {
		return false
	}
	return s.a.DB.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND m.user_id=? AND m.role<>'viewer'", r.I("workspace_id"), r.I("user_id")) > 0
}

// dropClients disconnects the programs of a stand whose line has ended.
func (s *service) dropClients(stand int64) {
	s.mu.Lock()
	vs := []*live{}
	for _, v := range s.live {
		vs = append(vs, v)
	}
	s.mu.Unlock()
	for _, v := range vs {
		v.mu.Lock()
		for _, p := range v.clients {
			if p.stand == stand {
				p.end("The line to the machine broke. Connect again.")
			}
		}
		v.mu.Unlock()
	}
}
