package app

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/mask"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// holdLimit is how long a person can keep a page.
const holdLimit = 15 * time.Minute

func validJSON(b []byte) bool { return json.Valid(b) }

// hold gives a running session to a person.
func (s *service) hold(r Row, user int64) error {
	v := s.liveOf(r.I("id"))
	if v == nil || r.S("status") != "running" {
		return userErr("The browser is not running.")
	}
	v.mu.Lock()
	if v.holder > 0 && v.holder != user {
		v.mu.Unlock()
		return userErr("Somebody else has the page.")
	}
	fresh := v.holder == 0
	if fresh {
		v.holder, v.heldAt = user, time.Now()
	}
	v.mu.Unlock()
	if !fresh {
		return nil
	}
	if !s.tell(r, wire.Hold, 0, wire.HoldMsg{On: true}) {
		v.mu.Lock()
		v.holder = 0
		v.mu.Unlock()
		return userErr("The machine is not connected right now.")
	}
	_, err := s.a.DB.Run("UPDATE rides SET held_by=?,held_at=? WHERE id=?", user, s.now(), r.I("id"))
	s.changed(r)
	return err
}

// release gives the page back to the program.
func (s *service) release(r Row) error {
	v := s.liveOf(r.I("id"))
	if v == nil {
		return nil
	}
	v.mu.Lock()
	was := v.holder
	secs := int64(time.Since(v.heldAt) / time.Second)
	v.holder = 0
	v.empty = time.Now()
	v.mu.Unlock()
	if was == 0 {
		return nil
	}
	s.tell(r, wire.Hold, 0, wire.HoldMsg{})
	_, err := s.a.DB.Run("UPDATE rides SET held_by=0,person_seconds=person_seconds+? WHERE id=?", secs, r.I("id"))
	s.changed(r)
	return err
}

// private reports whether a session shows an account that its owner has not shared: only that person may look at it or take it over.
func (s *service) private(r Row, user int64) bool {
	return r.I("profile_id") > 0 && r.I("user_id") != user && s.a.DB.Int("SELECT COUNT(*) FROM profiles WHERE id=? AND (shared=1 OR user_id=?)", r.I("profile_id"), user) == 0
}

// observe asks for quicker pictures while somebody looks.
func (s *service) observe(r Row, user int64, on bool) {
	v := s.liveOf(r.I("id"))
	if v == nil {
		return
	}
	v.mu.Lock()
	if on {
		v.watchers[user]++
	} else if v.watchers[user]--; v.watchers[user] <= 0 {
		delete(v.watchers, user)
	}
	n := len(v.watchers)
	v.mu.Unlock()
	if on || n == 0 {
		s.tell(r, wire.Watch, 0, wire.WatchMsg{On: n > 0})
	}
}

func (s *service) liveRoutes() {
	a := s.a
	open := []string{"", "/back", "/wipe"} // these never show what is in the browser
	member := func(pattern, role string, fn func(*ctx, Row) error) {
		m, p, _ := strings.Cut(pattern, " ")
		a.Member(m+" /app/sessions/{id}"+p, role, func(c *ctx) error {
			r, err := rideOf(a.DB, c.WSID(), c.ID("id"))
			if err != nil {
				return err
			}
			if !slices.Contains(open, p) && s.private(r, c.UID()) {
				return userErr("This session uses a profile that its owner has not shared.")
			}
			return fn(c, r)
		})
	}
	api := func(pattern, role string, fn func(*ctx, Row) error) {
		m, p, _ := strings.Cut(pattern, " ")
		a.API(m+" /api/v1/sessions/{id}"+p, role, func(c *ctx) error {
			r, err := rideOf(a.DB, c.WSID(), c.ID("id"))
			if err != nil {
				return err
			}
			if s.private(r, c.UID()) {
				return userErr("This session uses a profile that its owner has not shared.")
			}
			return fn(c, r)
		})
	}
	s.recordRoutes(func(p, role string, fn func(*ctx, Row) error) {
		member("GET /"+p, role, fn)
		api("GET /"+p, role, fn)
	})
	member("GET ", "viewer", func(c *ctx, r Row) error {
		if s.private(r, c.UID()) {
			return c.Render("session", Row{"Title": "Session " + r.S("id"), "R": r, "Private": true, "Spec": unjs[wire.StartMsg](r.S("spec")), "Names": s.names(c.WSID()), "Open": r.I("ended_at") == 0})
		}
		lines, err := a.DB.All("SELECT * FROM lines WHERE ride_id=? ORDER BY id LIMIT 3000", r.I("id"))
		if err != nil {
			return err
		}
		frames, err := a.DB.All("SELECT n,at,url,title FROM frames WHERE ride_id=? ORDER BY n", r.I("id"))
		if err != nil {
			return err
		}
		files, err := a.DB.All("SELECT * FROM files WHERE ride_id=? ORDER BY id", r.I("id"))
		if err != nil {
			return err
		}
		asks, err := a.DB.All("SELECT * FROM asks WHERE ride_id=? ORDER BY id", r.I("id"))
		if err != nil {
			return err
		}
		for _, l := range lines {
			l["sec"] = clock(l.I("at"))
		}
		for _, f := range frames {
			f["sec"] = clock(f.I("at"))
		}
		var queue int64
		if r.S("status") == "queued" {
			queue = a.DB.Int("SELECT COUNT(*) FROM rides WHERE workspace_id=? AND status='queued' AND id<?", c.WSID(), r.I("id"))
		}
		spec := unjs[wire.StartMsg](r.S("spec"))
		on := r.S("status") == "running"
		return c.Render("session", Row{"Title": "Session " + r.S("id"), "R": r, "Spec": spec, "Lines": lines, "Frames": frames, "Files": files, "Asks": asks, "On": on, "Open": r.I("ended_at") == 0, "Mine": on && r.I("held_by") == c.UID(), "Other": on && r.I("held_by") > 0 && r.I("held_by") != c.UID(), "Names": s.names(c.WSID()), "Queue": queue, "Most": r.I("seconds_max") / 60, "Machines": a.DB.Int("SELECT COUNT(*) FROM stands WHERE workspace_id=? AND status='active'", c.WSID()), "Connect": s.wsBase() + "/connect/" + r.S("id"), "MayWipe": r.I("ended_at") > 0 && !r.B("trimmed") && (c.Can("manager") || r.I("user_id") == c.UID() && c.Can("editor"))})
	})
	member("GET /live", "viewer", func(c *ctx, r Row) error {
		s.observe(r, c.UID(), true)
		defer s.observe(r, c.UID(), false)
		a.Hub.Stream(c.W, c.R, "ride:"+r.S("id"), "frame:"+r.S("id"), fmt.Sprintf("held:%d:%d", r.I("id"), c.UID()))
		return nil
	})
	member("POST /take", "editor", func(c *ctx, r Row) error {
		if err := s.hold(r, c.UID()); err != nil {
			return err
		}
		c.Audit("session.take", "#"+r.S("id"))
		return c.Go("/app/sessions/"+r.S("id"), "")
	})
	member("POST /back", "editor", func(c *ctx, r Row) error {
		if r.I("held_by") != c.UID() && !c.Can("manager") {
			return userErr("Only the person who has the page, or a manager, can give it back.")
		}
		if err := s.release(r); err != nil {
			return err
		}
		c.Audit("session.back", "#"+r.S("id"))
		return c.Go("/app/sessions/"+r.S("id"), "The program can go on.")
	})
	member("POST /input", "editor", func(c *ctx, r Row) error {
		var i wire.InputMsg
		if json.NewDecoder(io.LimitReader(c.R.Body, 64<<10)).Decode(&i) != nil {
			return c.JSON(400, Row{"error": "not readable"})
		}
		v := s.liveOf(r.I("id"))
		mine := false
		if v != nil {
			v.mu.Lock()
			mine = v.holder == c.UID()
			v.mu.Unlock()
		}
		if !mine {
			return c.JSON(409, Row{"error": "You no longer have this page."})
		}
		if i.Kind == "open" {
			if _, err := guard.Address(i.Text); err != nil {
				return c.JSON(422, Row{"error": err.Error()})
			}
		}
		if !s.tell(r, wire.Input, 0, i) {
			return c.JSON(409, Row{"error": "The machine is not connected right now."})
		}
		return c.JSON(200, Row{"ok": true})
	})
	member("POST /wipe", "editor", func(c *ctx, r Row) error {
		if !c.Can("manager") && r.I("user_id") != c.UID() {
			return platform.ErrForbidden
		}
		if r.I("ended_at") == 0 {
			return userErr("The session is still running.")
		}
		if err := s.wipe(r.I("id")); err != nil {
			return err
		}
		c.Audit("session.wipe", "#"+r.S("id"))
		return c.Go("/app/sessions/"+r.S("id"), "The recording was deleted.")
	})
	api("GET /lines", "viewer", func(c *ctx, r Row) error {
		after := Row{"n": c.F("after")}.I("n")
		rs, err := a.DB.All("SELECT id,at,kind,text,detail FROM lines WHERE ride_id=? AND id>? ORDER BY id LIMIT 1000", r.I("id"), after)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	api("GET /pictures", "viewer", func(c *ctx, r Row) error {
		rs, err := a.DB.All("SELECT n,at,url,title,size FROM frames WHERE ride_id=? ORDER BY n", r.I("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	api("GET /files", "viewer", func(c *ctx, r Row) error {
		rs, err := a.DB.All("SELECT id,name,size,way,created_at FROM files WHERE ride_id=? ORDER BY id", r.I("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	api("POST /files", "editor", func(c *ctx, r Row) error {
		if r.S("status") != "running" {
			return userErr("The browser is not running.")
		}
		b, err := io.ReadAll(io.LimitReader(c.R.Body, wire.MostFile+1))
		if err != nil || len(b) > wire.MostFile {
			return userErr("A file can have up to 5 megabytes.")
		}
		name := c.R.URL.Query().Get("name")
		if clean(name, 100) == "" {
			return userErr("Give the file a name: ?name=list.csv")
		}
		if a.DB.Int("SELECT COUNT(*) FROM files WHERE ride_id=? AND way='up'", r.I("id")) >= 20 {
			return userErr("A session takes 20 files.")
		}
		if !s.tell(r, wire.File, 0, wire.FileMsg{Name: name, Data: b}) {
			return userErr("The machine is not connected right now.")
		}
		if err := s.keepFile(r, name, b, "up"); err != nil {
			return err
		}
		return c.JSON(201, Row{"name": name, "size": len(b)})
	})
	// a question to a person
	api("POST /ask", "editor", func(c *ctx, r Row) error {
		var q struct {
			Question string `json:"question"`
			Kind     string `json:"kind"`
		}
		if err := body(c, &q); err != nil {
			return err
		}
		if q.Kind == "" {
			q.Kind = "question"
		}
		q.Question = clean(q.Question, 500)
		if !slices.Contains([]string{"question", "sign-in", "check"}, q.Kind) || q.Question == "" {
			return userErr("Write a question, and as kind one of question, sign-in and check.")
		}
		if r.S("status") != "running" {
			return userErr("The browser is not running.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM asks WHERE ride_id=? AND status='open'", r.I("id")) > 0 {
			return userErr("A question of this session is still open.")
		}
		id, err := a.DB.Insert("asks", Row{"workspace_id": c.WSID(), "ride_id": r.I("id"), "kind": q.Kind, "question": q.Question, "created_at": s.now()})
		if err != nil {
			return err
		}
		a.NotifyWorkspace(c.WSID(), "editor", "A program asks: "+platform.Trunc(80, q.Question), "/app/sessions/"+r.S("id"))
		s.changed(r)
		return c.JSON(201, Row{"id": id, "status": "open"})
	})
	api("GET /ask", "viewer", func(c *ctx, r Row) error {
		end := time.Now().Add(time.Duration(min(max(Row{"n": c.F("wait")}.I("n"), 0), 60)) * time.Second)
		for {
			q, err := got(a.DB.One("SELECT id,kind,question,status,answer,answered_at FROM asks WHERE ride_id=? ORDER BY id DESC LIMIT 1", r.I("id")))
			if err != nil {
				return err
			}
			if q.S("status") != "open" || time.Now().After(end) || c.R.Context().Err() != nil {
				return c.JSON(200, q)
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
	member("POST /asks/{ask}", "editor", func(c *ctx, r Row) error {
		text := mask.Block(c.F("answer"), 2000)
		st := "answered"
		if c.F("do") == "refuse" {
			st = "refused"
		} else if text == "" {
			text = "done"
		}
		if r.I("held_by") > 0 && r.I("held_by") != c.UID() {
			return userErr("Somebody else has the page.")
		}
		n, err := a.DB.Changed("UPDATE asks SET status=?,answer=?,user_id=?,answered_at=? WHERE id=? AND ride_id=? AND status='open'", st, text, c.UID(), s.now(), c.ID("ask"), r.I("id"))
		if err != nil {
			return err
		}
		if n == 0 {
			return userErr("This question is no longer open.")
		}
		if err := s.release(r); err != nil {
			return err
		}
		if v := s.liveOf(r.I("id")); v != nil {
			v.mu.Lock()
			v.empty = time.Now()
			v.mu.Unlock()
		}
		c.Audit("session.answer", "#"+r.S("id"))
		s.changed(r)
		return c.Go("/app/sessions/"+r.S("id"), "The program has your answer.")
	})
	a.Member("GET /app/waiting", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT q.*,r.purpose,r.held_by FROM asks q JOIN rides r ON r.id=q.ride_id WHERE q.workspace_id=? AND q.status='open' ORDER BY q.id", c.WSID())
		if err != nil {
			return err
		}
		pages, err := a.DB.All("SELECT * FROM alarms WHERE workspace_id=? AND kind='person' AND ended_at=0 ORDER BY id DESC LIMIT 100", c.WSID())
		if err != nil {
			return err
		}
		old, err := a.DB.All("SELECT q.*,r.purpose FROM asks q JOIN rides r ON r.id=q.ride_id WHERE q.workspace_id=? AND q.status<>'open' ORDER BY q.id DESC LIMIT 20", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("waiting", Row{"Title": "Waiting for a person", "Rows": rs, "Pages": pages, "Old": old, "Names": s.names(c.WSID())})
	})
}

func clock(ms int64) string {
	t := ms / 1000
	return strconv.FormatInt(t/60, 10) + ":" + fmt.Sprintf("%02d", t%60)
}
