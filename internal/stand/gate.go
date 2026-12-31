package stand

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
)

// gate is the only way out of a browser: a small proxy on this machine that checks every address.
type gate struct {
	policy  *guard.Policy
	blocked func(where, why string)
	ln      net.Listener
	srv     *http.Server
	tr      *http.Transport
	open    chan struct{}
	bytes   atomic.Int64
	mu      sync.Mutex
	conns   map[net.Conn]bool
	closed  bool
}

const mostConns = 256

func newGate(ln net.Listener, p *guard.Policy, blocked func(where, why string)) *gate {
	g := &gate{policy: p, blocked: blocked, ln: ln, open: make(chan struct{}, mostConns), conns: map[net.Conn]bool{}}
	g.tr = &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: 6, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 60 * time.Second,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			h, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			c, err := p.Connect(ctx, h, port)
			if err != nil {
				return nil, err
			}
			return g.count(c), nil
		}}
	g.srv = &http.Server{Handler: g, ReadHeaderTimeout: 15 * time.Second}
	go func() { _ = g.srv.Serve(ln) }()
	return g
}

type counted struct {
	net.Conn
	g    *gate
	once sync.Once
}

func (g *gate) count(c net.Conn) net.Conn {
	x := &counted{Conn: c, g: g}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		_ = c.Close()
		return c
	}
	g.conns[x] = true
	g.mu.Unlock()
	return x
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.g.bytes.Add(int64(n))
	return n, err
}

func (c *counted) Close() error {
	c.once.Do(func() { c.g.mu.Lock(); delete(c.g.conns, c); c.g.mu.Unlock() })
	return c.Conn.Close()
}

func (g *gate) close() {
	g.mu.Lock()
	g.closed = true
	cs := []net.Conn{}
	for c := range g.conns {
		cs = append(cs, c)
	}
	g.mu.Unlock()
	_ = g.srv.Close()
	for _, c := range cs {
		_ = c.Close()
	}
	g.tr.CloseIdleConnections()
}

// nowhere is where Chrome sends its own questions to its maker. The gate drops them without a line in the record.
const nowhere = "off.invalid"

func (g *gate) refuse(w http.ResponseWriter, where string, err error) {
	var r guard.Refusal
	if errors.As(err, &r) {
		if g.blocked != nil {
			g.blocked(where, string(r))
		}
		http.Error(w, "Cabstand did not open this address: "+string(r)+".", http.StatusForbidden)
		return
	}
	http.Error(w, "The site could not be reached.", http.StatusBadGateway)
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case g.open <- struct{}{}:
		defer func() { <-g.open }()
	default:
		http.Error(w, "Too many connections.", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodConnect {
		g.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "Only web pages pass here.", http.StatusBadRequest)
		return
	}
	port := r.URL.Port()
	if port == "" {
		port = "80"
	}
	if r.URL.Host == nowhere {
		http.Error(w, "", http.StatusForbidden)
		return
	}
	if err := g.policy.Check(r.URL.Hostname(), port); err != nil {
		g.refuse(w, r.URL.Hostname(), err)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Host = r.URL.Host // the name that was checked is the name that is asked
	hop(out.Header)
	rs, err := g.tr.RoundTrip(out)
	if err != nil {
		g.refuse(w, r.URL.Hostname(), err)
		return
	}
	defer rs.Body.Close()
	hop(rs.Header)
	for k, v := range rs.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(rs.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := rs.Body.Read(buf)
		if n > 0 {
			if _, e := w.Write(buf[:n]); e != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler) // the browser has to see that the answer is not complete
		}
	}
}

func hop(h http.Header) {
	for _, f := range h.Values("Connection") {
		for _, k := range strings.Split(f, ",") {
			h.Del(strings.TrimSpace(k))
		}
	}
	for _, k := range []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(k)
	}
}

func (g *gate) tunnel(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "not an address", http.StatusBadRequest)
		return
	}
	far, err := g.policy.Connect(r.Context(), host, port)
	if err != nil {
		g.refuse(w, host, err)
		return
	}
	far = g.count(far)
	defer far.Close()
	near, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	near = g.count(near)
	defer near.Close()
	_ = near.SetDeadline(time.Time{})
	if _, err := near.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(far, buf); half(far); done <- struct{}{} }()
	go func() { _, _ = io.Copy(near, far); half(near); done <- struct{}{} }()
	<-done
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
}

func half(c net.Conn) {
	if x, ok := c.(*counted); ok {
		if t, ok := x.Conn.(*net.TCPConn); ok {
			_ = t.CloseWrite()
			return
		}
	}
	_ = c.Close()
}
