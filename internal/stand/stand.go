// Package stand is the program on a machine with a browser. It connects outward to the server, so the machine needs no open port,
// and starts one fresh browser for each session.
package stand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/cdp"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/robots"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// Config belongs to the owner of the machine. The server cannot change any of it.
type Config struct {
	Server, Token, Dir, Chrome string
	Capacity                   int
	Private                    []guard.Site // private addresses that browsers may open
	MemoryMB                   int64
	NoSandbox                  bool
	Ports                      string // range for the gates of the sessions, such as 9890-9899
	Resolve                    func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial                       func(ctx context.Context, network, addr string) (net.Conn, error)
	Debug                      bool
	// Patience is how long browsers stay open without a line to the server.
	Patience time.Duration
}

// Stand is the running program.
type Stand struct {
	cfg     Config
	version string
	robots  *memo
	mu      sync.Mutex
	runs    map[int64]*session
	link    *link
	backlog []wire.Msg
	weight  int
	lost    time.Time
}

type link struct {
	out  chan wire.Msg
	done chan struct{}
	once sync.Once
}

func (l *link) cut() { l.once.Do(func() { close(l.done) }) }

// New checks the machine.
func New(cfg Config) (*Stand, error) {
	if !canRun {
		return nil, errors.New("a stand runs on Linux and macOS. The server itself also runs on Windows")
	}
	if cfg.Capacity < 1 || cfg.Capacity > 100 {
		return nil, errors.New("the number of browsers has to be between 1 and 100")
	}
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = 2000
	}
	if cfg.Patience == 0 {
		cfg.Patience = 40 * time.Second
	}
	p, err := Find(cfg.Chrome)
	if err != nil {
		return nil, err
	}
	cfg.Chrome = p
	if cfg.Dir, err = filepath.Abs(cfg.Dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	return &Stand{cfg: cfg, version: Release(p), robots: &memo{m: map[string]memoed{}}, runs: map[int64]*session{}, lost: time.Now()}, nil
}

func (st *Stand) log(f string, a ...any) { slog.Info("stand: " + fmt.Sprintf(f, a...)) }

func (st *Stand) quiet() io.Writer {
	if st.cfg.Debug {
		return os.Stderr
	}
	return nil
}

func (st *Stand) mark(about string) string { return robots.Name + "/1.0 (+" + about + ")" }

// agent is the honest name of the browser: what it is, that no person sits in front of it, and where to read more.
func (st *Stand) agent(about string) string {
	sys := "X11; Linux x86_64"
	if runtime.GOOS == "darwin" {
		sys = "Macintosh; Intel Mac OS X 10_15_7"
	}
	major, _, _ := strings.Cut(st.version, ".")
	if _, err := strconv.Atoi(major); err != nil {
		major = "0"
	}
	return "Mozilla/5.0 (" + sys + ") AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/" + major + ".0.0.0 Safari/537.36 " + st.mark(about)
}

// listen opens the gate of a session on this machine only.
func (st *Stand) listen() (net.Listener, error) {
	from, to, ok := strings.Cut(st.cfg.Ports, "-")
	if !ok {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	a, e1 := strconv.Atoi(from)
	b, e2 := strconv.Atoi(to)
	if e1 != nil || e2 != nil {
		return nil, errors.New("write the ports as 9890-9899")
	}
	for p := a; p <= b; p++ {
		if ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			return ln, nil
		}
	}
	return nil, errors.New("no free port for the gate of a session")
}

type memoed struct {
	f  *robots.File
	at time.Time
}

// memo remembers robots.txt files for ten minutes.
type memo struct {
	mu sync.Mutex
	m  map[string]memoed
}

func (m *memo) get(k string) *robots.File {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x, ok := m.m[k]; ok && time.Since(x.at) < 10*time.Minute {
		return x.f
	}
	return nil
}

func (m *memo) put(k string, f *robots.File) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.m) > 1000 {
		m.m = map[string]memoed{}
	}
	m.m[k] = memoed{f, time.Now()}
}

func lasting(t string) bool {
	return t == wire.Ended || t == wire.Result || t == wire.Events || t == wire.Download || t == wire.Started
}

// send puts a message on the line. Without a line, what matters waits for the next one and the rest is dropped.
func (st *Stand) send(m wire.Msg) {
	st.mu.Lock()
	l := st.link
	if l == nil {
		st.later(m)
		st.mu.Unlock()
		return
	}
	st.mu.Unlock()
	if m.T == wire.Frame { // pictures give way
		select {
		case l.out <- m:
		default:
		}
		return
	}
	select {
	case l.out <- m:
	case <-l.done:
		st.mu.Lock()
		st.later(m)
		st.mu.Unlock()
	}
}

func (st *Stand) later(m wire.Msg) {
	if lasting(m.T) && (st.weight+len(m.D) < 64<<20 || m.T == wire.Ended) {
		st.backlog = append(st.backlog, m)
		st.weight += len(m.D)
	}
}

func (st *Stand) forget(id int64) { st.mu.Lock(); delete(st.runs, id); st.mu.Unlock() }

// Run keeps the line to the server until ctx ends, then closes every browser.
func (st *Stand) Run(ctx context.Context) error {
	unlock, ok := only(st.cfg.Dir)
	if !ok {
		return errors.New("another stand uses the folder " + st.cfg.Dir)
	}
	defer unlock()
	if n := sweep(st.cfg.Dir); n > 0 {
		st.log("ended %d processes that an earlier run left behind", n)
	}
	defer st.closeAll("The stand was stopped.")
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				st.mu.Lock()
				alone := st.link == nil && time.Since(st.lost) > st.cfg.Patience
				st.mu.Unlock()
				if alone {
					st.closeAll("The line to the server was gone.")
				}
			}
		}
	}()
	pause := time.Second
	for ctx.Err() == nil {
		at := time.Now()
		err := st.connect(ctx)
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errRefused) {
			return err
		}
		if time.Since(at) > time.Minute {
			pause = time.Second
		}
		st.log("no line to the server (%v), next try in %v", err, pause)
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(pause*2, 15*time.Second)
	}
	return nil
}

func (st *Stand) closeAll(why string) {
	st.mu.Lock()
	ss := []*session{}
	for _, s := range st.runs {
		ss = append(ss, s)
	}
	st.mu.Unlock()
	for _, s := range ss {
		s.cancel(ending{"failed", why})
	}
	for _, s := range ss {
		select {
		case <-s.over:
		case <-time.After(15 * time.Second):
		}
	}
}

var errRefused = errors.New("the server does not know this stand; connect it again in the panel")

func (st *Stand) connect(ctx context.Context) error {
	base := strings.TrimRight(st.cfg.Server, "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return errors.New("the address of the server has to begin with http:// or https://")
	}
	dctx, stop := context.WithTimeout(ctx, 20*time.Second)
	h := http.Header{"Authorization": {"Bearer " + st.cfg.Token}}
	c, rs, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(base, "http")+"/api/v1/stand/line", &websocket.DialOptions{HTTPHeader: h, HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	stop()
	if err != nil {
		if rs != nil && rs.StatusCode == 401 {
			return errRefused
		}
		return errors.New("not reachable")
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(wire.MostMessage)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st.mu.Lock()
	hello := wire.HelloMsg{Version: wire.Version, Chrome: st.version, System: runtime.GOOS + "/" + runtime.GOARCH, Capacity: st.cfg.Capacity, Private: []string{}, Running: []int64{}}
	for _, p := range st.cfg.Private {
		hello.Private = append(hello.Private, p.String())
	}
	for id := range st.runs {
		hello.Running = append(hello.Running, id)
	}
	st.mu.Unlock()
	if err := write(cctx, c, wire.Pack(wire.Hello, 0, 0, hello)); err != nil {
		return err
	}
	var w wire.WelcomeMsg
	m, err := read(cctx, c)
	if err != nil {
		return err
	}
	if m.T != wire.Welcome || json.Unmarshal(m.D, &w) != nil {
		return errors.New("the server speaks another version")
	}
	st.log("connected as “%s” with room for %d browsers", w.Name, st.cfg.Capacity)
	l := &link{out: make(chan wire.Msg, 2048), done: make(chan struct{})}
	st.mu.Lock()
	for id, s := range st.runs {
		if !slices.Contains(w.Keep, id) && slices.Contains(hello.Running, id) {
			s.cancel(ending{"failed", "The server no longer knew this session."})
		}
	}
	old := st.backlog
	st.backlog, st.weight = nil, 0
	st.mu.Unlock()
	for i, m := range old {
		if err := write(cctx, c, m); err != nil {
			st.mu.Lock()
			st.backlog = append(old[i:len(old):len(old)], st.backlog...)
			st.mu.Unlock()
			return err
		}
	}
	st.mu.Lock()
	more := st.backlog // written while the old ones were on their way
	st.backlog, st.weight = nil, 0
	for _, m := range more {
		if len(l.out) < cap(l.out) {
			l.out <- m
		}
	}
	st.link = l
	st.mu.Unlock()
	defer func() {
		l.cut()
		st.mu.Lock()
		st.link, st.lost = nil, time.Now()
		for {
			select {
			case m := <-l.out:
				st.later(m)
				continue
			default:
			}
			break
		}
		ss := []*session{}
		for _, s := range st.runs {
			ss = append(ss, s)
		}
		st.mu.Unlock()
		for _, s := range ss { // the programs were connected through the server
			go s.alone()
		}
	}()
	go func() {
		defer cancel()
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-cctx.Done():
				return
			case m := <-l.out:
				if write(cctx, c, m) != nil {
					st.mu.Lock()
					st.later(m)
					st.mu.Unlock()
					return
				}
			case <-ping.C:
				p, stop := context.WithTimeout(cctx, 15*time.Second)
				err := c.Ping(p)
				stop()
				if err != nil {
					return
				}
			}
		}
	}()
	for {
		m, err := read(cctx, c)
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				return errRefused
			}
			return err
		}
		st.handle(ctx, m)
	}
}

func write(ctx context.Context, c *websocket.Conn, m wire.Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return nil //nolint:nilerr // one message that cannot be written must not end the line
	}
	w, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	return c.Write(w, websocket.MessageText, b)
}

func read(ctx context.Context, c *websocket.Conn) (wire.Msg, error) {
	var m wire.Msg
	_, b, err := c.Read(ctx)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, err
}

// alone disconnects the programs of a session whose line has broken. They connect again when the line is back.
func (s *session) alone() {
	for _, id := range s.mux.Everybody() {
		s.mux.Part(id)
	}
	s.mu.Lock()
	was := s.held
	s.held, s.watched = false, false
	s.mu.Unlock()
	if was {
		s.mux.Hold(false)
	}
}

func (st *Stand) handle(ctx context.Context, m wire.Msg) {
	if m.T == wire.Start {
		var spec wire.StartMsg
		if json.Unmarshal(m.D, &spec) != nil {
			return
		}
		st.start(ctx, m.S, spec)
		return
	}
	st.mu.Lock()
	s := st.runs[m.S]
	st.mu.Unlock()
	if s == nil {
		return
	}
	if m.T == wire.Stop {
		var e wire.EndedMsg
		_ = json.Unmarshal(m.D, &e)
		if e.Status == "" {
			e.Status = "done"
		}
		s.cancel(ending{e.Status, e.Why})
		return
	}
	select {
	case s.inbox <- m:
	default: // a program that sends faster than the browser works
		if m.C != 0 {
			go s.mux.Part(m.C)
			st.send(wire.Pack(wire.Shut, m.S, m.C, nil))
		}
	}
}

func (st *Stand) start(ctx context.Context, id int64, spec wire.StartMsg) {
	spec.Seconds = min(max(spec.Seconds, 5), 24*3600)
	spec.Width, spec.Height = min(max(spec.Width, 200), 4000), min(max(spec.Height, 200), 4000)
	st.mu.Lock()
	_, twice := st.runs[id]
	full := len(st.runs) >= st.cfg.Capacity
	if twice || full {
		st.mu.Unlock()
		if full && !twice {
			st.send(wire.Pack(wire.Ended, id, 0, wire.EndedMsg{Status: "failed", Why: "The machine had no room for another browser."}))
		}
		return
	}
	s := &session{st: st, id: id, spec: spec, dir: filepath.Join(st.cfg.Dir, fmt.Sprintf("s-%d", id)), inbox: make(chan wire.Msg, 1024), begun: time.Now(), over: make(chan struct{}),
		tabs: map[string]*tab{}, pages: map[string]bool{}, reqs: map[string]request{}, contexts: map[string]bool{}, files: map[string]string{}, loads: map[string]string{}, document: map[string]document{}, flight: map[string]bool{}, loaded: make(chan string, 64)}
	s.mux = cdp.NewMux(func(b []byte) error { return s.chrome.write(b) })
	s.ctx, s.cancel = context.WithCancelCause(context.WithoutCancel(ctx))
	st.runs[id] = s
	st.mu.Unlock()
	go s.run()
}
