package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// packet is a message of the protocol. It is always written again from its parts, so that a message
// with doubled or oddly written names cannot mean one thing here and another in the browser.
type packet struct {
	ID        *int64          `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *Error          `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

// Error is an answer of the browser that something did not work.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// ErrGone is returned when the browser has been closed.
var ErrGone = errors.New("the browser is closed")

type waiting struct {
	who    int64
	orig   int64
	sess   string // as the program wrote it
	method string
	out    chan packet
}

type client struct {
	root string
	kids map[string]bool
	send func([]byte)
	held [][]byte
	size int
}

// Mux lets several programs and the stand itself talk to one browser over one pipe.
// Each program has its own browser session, so nobody receives the answers or events of others.
type Mux struct {
	Filter *Filter
	Event  func(sess, method string, params json.RawMessage)          // events of the stand's own sessions
	Leave  func(who int64)                                            // a program asked to close the browser
	Used   func(method string, params map[string]any, refused string) // a program sent a command

	write   func([]byte) error
	mu      sync.Mutex
	next    int64
	wait    map[int64]waiting
	clients map[int64]*client
	owner   map[string]int64 // protocol session -> program
	hold    bool
	person  bool // a person has had the page, so what was sent then stays unread
	gone    bool
	done    chan struct{}
}

// NewMux needs a way to write to the browser.
func NewMux(write func([]byte) error) *Mux {
	return &Mux{write: write, wait: map[int64]waiting{}, clients: map[int64]*client{}, owner: map[string]int64{}, done: make(chan struct{})}
}

func (m *Mux) post(w waiting, method string, params json.RawMessage, sess string) error {
	m.mu.Lock()
	if m.gone {
		m.mu.Unlock()
		return ErrGone
	}
	m.next++
	id := m.next
	m.wait[id] = w
	m.mu.Unlock()
	b, err := json.Marshal(packet{ID: &id, Method: method, Params: params, SessionID: sess})
	if err == nil {
		err = m.write(b)
	}
	if err != nil {
		m.mu.Lock()
		delete(m.wait, id)
		m.mu.Unlock()
	}
	return err
}

// Do sends a command of the stand itself and waits for the answer.
func (m *Mux) Do(ctx context.Context, sess, method string, params any, out any) error {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	ch := make(chan packet, 1)
	if err := m.post(waiting{out: ch, method: method}, method, raw, sess); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return ErrGone
	case p := <-ch:
		if p.Error != nil {
			return fmt.Errorf("%s: %w", method, p.Error)
		}
		if out != nil {
			return json.Unmarshal(p.Result, out)
		}
		return nil
	}
}

// Send sends a command and does not wait.
func (m *Mux) Send(sess, method string, params any) {
	b, err := json.Marshal(params)
	if err != nil || params == nil {
		b = nil
	}
	_ = m.post(waiting{method: method}, method, b, sess)
}

// Close wakes everybody who waits.
func (m *Mux) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.gone {
		m.gone = true
		close(m.done)
	}
}

// Join connects a program. send must not block.
func (m *Mux) Join(ctx context.Context, who int64, send func([]byte)) error {
	var r struct{ SessionID string }
	if err := m.Do(ctx, "", "Target.attachToBrowserTarget", nil, &r); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients[who] = &client{root: r.SessionID, kids: map[string]bool{}, send: send}
	m.owner[r.SessionID] = who
	return nil
}

// Part disconnects a program. The pages it opened stay.
func (m *Mux) Part(who int64) {
	m.mu.Lock()
	c := m.clients[who]
	delete(m.clients, who)
	for s, o := range m.owner {
		if o == who {
			delete(m.owner, s)
		}
	}
	for id, w := range m.wait {
		if w.who == who && w.out == nil {
			delete(m.wait, id)
		}
	}
	m.mu.Unlock()
	if c != nil {
		m.Send("", "Target.detachFromTarget", map[string]string{"sessionId": c.root})
	}
}

// Clients is the number of connected programs.
func (m *Mux) Clients() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.clients) }

// Hold gives the page to a person. When it comes back, commands that waited are carried out in their order.
func (m *Mux) Hold(on bool) {
	if on {
		m.mu.Lock()
		m.hold, m.person = true, true
		m.mu.Unlock()
		return
	}
	type late struct {
		who int64
		b   []byte
	}
	for { // new commands keep waiting behind the old ones until nothing waits
		ls := []late{}
		m.mu.Lock()
		for who, c := range m.clients {
			for _, b := range c.held {
				ls = append(ls, late{who, b})
			}
			c.held, c.size = nil, 0
		}
		if len(ls) == 0 {
			m.hold = false
		}
		m.mu.Unlock()
		if len(ls) == 0 {
			return
		}
		for _, l := range ls {
			m.from(l.who, l.b, true)
		}
	}
}

const mostHeld = 500

// From takes one message of a program.
func (m *Mux) From(who int64, b []byte) { m.from(who, b, false) }

func (m *Mux) from(who int64, b []byte, late bool) {
	var p packet
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	m.mu.Lock()
	c := m.clients[who]
	hold := m.hold
	person := m.person
	m.mu.Unlock()
	if c == nil {
		return
	}
	if d.Decode(&p) != nil || p.ID == nil || p.Method == "" {
		m.tell(c, packet{Error: &Error{Code: -32600, Message: "A message needs a number as id and a method."}})
		return
	}
	no := func(why string) {
		m.tell(c, packet{ID: p.ID, SessionID: p.SessionID, Error: &Error{Code: -32000, Message: why}})
	}
	if hold && !late && waits(p.Method) {
		m.mu.Lock()
		full := len(c.held) >= mostHeld || c.size+len(b) > 8<<20
		if !full {
			c.held, c.size = append(c.held, bytes.Clone(b)), c.size+len(b)
		}
		m.mu.Unlock()
		if full {
			no("A person has the page and too many commands wait already.")
		}
		return
	}
	params := map[string]any{}
	if len(p.Params) > 0 && !bytes.Equal(bytes.TrimSpace(p.Params), []byte("null")) {
		pd := json.NewDecoder(bytes.NewReader(p.Params))
		pd.UseNumber()
		if pd.Decode(&params) != nil {
			no("The parameters could not be read.")
			return
		}
	}
	if person && p.Method == "Network.getRequestPostData" {
		no("A person has used this session, so sent forms can no longer be read.")
		return
	}
	v, why := m.Filter.check(p.Method, params)
	if m.Used != nil {
		if v != refuse {
			why = ""
		}
		m.Used(p.Method, params, why)
	}
	sess := c.root
	if p.SessionID != "" {
		m.mu.Lock()
		known := c.kids[p.SessionID]
		m.mu.Unlock()
		if !known {
			m.tell(c, packet{ID: p.ID, SessionID: p.SessionID, Error: &Error{Code: -32001, Message: "Session with given id not found."}})
			return
		}
		sess = p.SessionID
	}
	switch v {
	case refuse:
		no(why)
		return
	case fine:
		m.tell(c, packet{ID: p.ID, SessionID: p.SessionID, Result: json.RawMessage("{}")})
		return
	case leave:
		m.tell(c, packet{ID: p.ID, SessionID: p.SessionID, Result: json.RawMessage("{}")})
		if m.Leave != nil {
			m.Leave(who)
		}
		return
	}
	if p.Method == "Target.detachFromTarget" {
		if s, _ := params["sessionId"].(string); s != "" {
			m.mu.Lock()
			known := c.kids[s]
			m.mu.Unlock()
			if !known {
				no("Session with given id not found.")
				return
			}
		}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		no("The parameters could not be read.")
		return
	}
	if m.post(waiting{who: who, orig: *p.ID, sess: p.SessionID, method: p.Method}, p.Method, raw, sess) != nil {
		no(ErrGone.Error())
	}
}

func (m *Mux) tell(c *client, p packet) {
	if b, err := json.Marshal(p); err == nil {
		c.send(b)
	}
}

// Deliver takes one message of the browser.
func (m *Mux) Deliver(b []byte) {
	var p packet
	if json.Unmarshal(b, &p) != nil {
		return
	}
	if p.ID != nil {
		m.mu.Lock()
		w, ok := m.wait[*p.ID]
		delete(m.wait, *p.ID)
		c := m.clients[w.who]
		if ok && c != nil && p.Error == nil && (w.method == "Target.attachToTarget" || w.method == "Target.attachToBrowserTarget") {
			var r struct{ SessionID string }
			if json.Unmarshal(p.Result, &r) == nil && r.SessionID != "" {
				c.kids[r.SessionID] = true
				m.owner[r.SessionID] = w.who
			}
		}
		m.mu.Unlock()
		switch {
		case !ok:
		case w.out != nil:
			w.out <- p
		case c != nil:
			id := w.orig
			m.tell(c, packet{ID: &id, SessionID: w.sess, Result: p.Result, Error: p.Error})
		}
		return
	}
	m.mu.Lock()
	who, theirs := m.owner[p.SessionID]
	theirs = theirs && p.SessionID != ""
	c := m.clients[who]
	hold := m.hold
	if theirs && c != nil && (p.Method == "Target.attachedToTarget" || p.Method == "Target.detachedFromTarget") {
		var r struct{ SessionID string }
		if json.Unmarshal(p.Params, &r) == nil && r.SessionID != "" {
			if p.Method == "Target.attachedToTarget" {
				c.kids[r.SessionID] = true
				m.owner[r.SessionID] = who
			} else {
				defer func() {
					m.mu.Lock()
					delete(c.kids, r.SessionID)
					delete(m.owner, r.SessionID)
					m.mu.Unlock()
				}()
			}
		}
	}
	m.mu.Unlock()
	if !theirs {
		if m.Event != nil {
			m.Event(p.SessionID, p.Method, p.Params)
		}
		return
	}
	if c == nil {
		return
	}
	if hold && (p.Method == "Network.requestWillBeSent" || p.Method == "Fetch.requestPaused") {
		p.Params = withoutForm(p.Params)
	}
	if m.Filter.Profile && (p.Method == "Network.requestWillBeSentExtraInfo" || p.Method == "Network.responseReceivedExtraInfo") {
		p.Params = withoutCookies(p.Params)
	}
	out := packet{Method: p.Method, Params: p.Params, SessionID: p.SessionID}
	if out.SessionID == c.root {
		out.SessionID = ""
	}
	m.tell(c, out)
}

func change(raw json.RawMessage, fn func(map[string]any)) json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v := map[string]any{}
	if d.Decode(&v) != nil {
		return json.RawMessage("{}")
	}
	fn(v)
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// withoutForm removes what a person has typed into a form from the news about its request.
func withoutForm(raw json.RawMessage) json.RawMessage {
	return change(raw, func(v map[string]any) {
		if r, ok := v["request"].(map[string]any); ok {
			delete(r, "postData")
			delete(r, "postDataEntries")
		}
	})
}

func withoutCookies(raw json.RawMessage) json.RawMessage {
	return change(raw, func(v map[string]any) {
		delete(v, "associatedCookies")
		delete(v, "blockedCookies")
		delete(v, "headersText")
		if h, ok := v["headers"].(map[string]any); ok {
			for k := range h {
				switch lower(k) {
				case "cookie", "set-cookie", "authorization":
					delete(h, k)
				}
			}
		}
	})
}

func lower(s string) string { return string(bytes.ToLower([]byte(s))) }

// Everybody lists the connected programs.
func (m *Mux) Everybody() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []int64{}
	for id := range m.clients {
		out = append(out, id)
	}
	return out
}
