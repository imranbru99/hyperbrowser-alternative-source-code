// Package wire holds the messages between the server and a stand, the program on a machine with a browser.
// Both ends send them as text frames of one WebSocket that the stand opens.
package wire

import "encoding/json"

// Version changes when the two ends no longer understand each other.
const Version = 1

// Limits that both ends know.
const (
	MostMessage = 24 << 20 // one message on the line
	MostCommand = 8 << 20  // one command of a program
	MostFile    = 5 << 20  // one file, up or down
	MostPages   = 20       // open pages in one session
	MostClients = 4        // programs connected to one session
)

// Msg is one message. T says what D holds.
type Msg struct {
	T string          `json:"t"`
	S int64           `json:"s,omitempty"` // session
	C int64           `json:"c,omitempty"` // connection of a program
	D json.RawMessage `json:"d,omitempty"`
}

// Kinds of messages. The server sends Start, Stop, Open, Shut, Command, Hold, Input, File, Watch and Refresh.
// The stand sends Hello, Started, Ended, Answer, Shut, Frame, Events, Download, Result and Reply.
const (
	Hello    = "hello"
	Welcome  = "welcome"
	Start    = "start"
	Started  = "started"
	Stop     = "stop"
	Ended    = "ended"
	Open     = "open"
	Shut     = "shut"
	Command  = "command"
	Answer   = "answer"
	Hold     = "hold"
	Input    = "input"
	File     = "file"
	Watch    = "watch"
	Frame    = "frame"
	Events   = "events"
	Download = "download"
	Result   = "result"
)

// HelloMsg introduces a stand.
type HelloMsg struct {
	Version  int      `json:"version"`
	Chrome   string   `json:"chrome"`
	System   string   `json:"system"`
	Capacity int      `json:"capacity"`
	Private  []string `json:"private"`
	Running  []int64  `json:"running"` // sessions whose browser is still open
}

// WelcomeMsg answers it.
type WelcomeMsg struct {
	Name string  `json:"name"`
	Keep []int64 `json:"keep"` // sessions that go on; the others are closed
}

// Cookie is one cookie of a profile, in the words of the DevTools protocol.
type Cookie struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain"`
	Path         string  `json:"path"`
	Expires      float64 `json:"expires,omitempty"`
	HTTPOnly     bool    `json:"httpOnly,omitempty"`
	Secure       bool    `json:"secure,omitempty"`
	SameSite     string  `json:"sameSite,omitempty"`
	SourceScheme string  `json:"sourceScheme,omitempty"`
}

// StartMsg is everything a stand needs for one session.
type StartMsg struct {
	Seconds   int      `json:"seconds"`
	Sites     []string `json:"sites"`
	Closed    []string `json:"closed"`
	Width     int      `json:"width"`
	Height    int      `json:"height"`
	Language  string   `json:"language"`
	Zone      string   `json:"zone"`
	Downloads bool     `json:"downloads"`
	Record    bool     `json:"record"`
	Profile   bool     `json:"profile"`
	Jar       []Cookie `json:"jar,omitempty"`
	JarSites  []string `json:"jarSites,omitempty"`
	About     string   `json:"about"` // address that explains the robot
	Call      *Call    `json:"call,omitempty"`
	First     string   `json:"first,omitempty"` // page that is open at the start
}

// Call is a page that is fetched without a program.
type Call struct {
	URL      string            `json:"url"`
	Want     []string          `json:"want"`
	Fields   map[string]string `json:"fields,omitempty"`
	Selector string            `json:"selector,omitempty"`
	WaitFor  string            `json:"waitFor,omitempty"`
	Seconds  int               `json:"seconds"`
	Sitemap  bool              `json:"sitemap,omitempty"` // read robots.txt and the site map only
}

// ResultMsg is what came out of a call.
type ResultMsg struct {
	Verdict string            `json:"verdict"` // done, robots, person, refused, failed
	Why     string            `json:"why,omitempty"`
	URL     string            `json:"url"`
	Status  int               `json:"status"`
	Title   string            `json:"title"`
	Lang    string            `json:"lang,omitempty"`
	Text    string            `json:"text,omitempty"`
	MD      string            `json:"markdown,omitempty"`
	HTML    string            `json:"html,omitempty"`
	Links   []Link            `json:"links,omitempty"`
	Fields  map[string]any    `json:"fields,omitempty"`
	Missing []string          `json:"missing,omitempty"`
	Picture []byte            `json:"picture,omitempty"`
	PDF     []byte            `json:"pdf,omitempty"`
	Pages   []string          `json:"pages,omitempty"` // from the site map
	Delay   int               `json:"delay,omitempty"` // seconds asked for by robots.txt
	Cut     bool              `json:"cut,omitempty"`   // something was too long and has been shortened
	Notes   map[string]string `json:"notes,omitempty"`
}

// Link is an address on a page with its words.
type Link struct {
	URL  string `json:"url"`
	Text string `json:"text"`
}

// Event is one line of a recording.
type Event struct {
	At     int64  `json:"at"` // milliseconds since the start
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
}

// FrameMsg is one picture.
type FrameMsg struct {
	At    int64  `json:"at"`
	URL   string `json:"url"`
	Title string `json:"title"`
	Keep  bool   `json:"keep"` // for the recording, not only for those who watch
	JPEG  []byte `json:"jpeg"`
}

// EndedMsg closes a session.
type EndedMsg struct {
	Status   string   `json:"status"` // done, failed, expired
	Why      string   `json:"why"`
	Jar      []Cookie `json:"jar,omitempty"`
	JarOK    bool     `json:"jarOK,omitempty"`
	Requests int64    `json:"requests"`
	Blocked  int64    `json:"blocked"`
	Bytes    int64    `json:"bytes"`
	Memory   int64    `json:"memory"` // the most it used, in megabytes
}

// HoldMsg gives the page to a person, or back to the program.
type HoldMsg struct {
	On bool `json:"on"`
}

// InputMsg is one movement of a person.
type InputMsg struct {
	Kind string  `json:"kind"` // click, type, key, scroll, open, back, reload
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Text string  `json:"text"`
	DY   float64 `json:"dy"`
}

// FileMsg is a file for the session, or a download from it.
type FileMsg struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// WatchMsg asks for quicker pictures while somebody looks.
type WatchMsg struct {
	On bool `json:"on"`
}

// Pack makes a message.
func Pack(t string, s, c int64, v any) Msg {
	m := Msg{T: t, S: s, C: c}
	if v != nil {
		m.D, _ = json.Marshal(v)
	}
	return m
}
