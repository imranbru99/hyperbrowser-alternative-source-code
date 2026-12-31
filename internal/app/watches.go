package app

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/page"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

var (
	rhythms = map[int64]string{900: "every 15 minutes", 3600: "every hour", 21600: "every 6 hours", 86400: "every day", 604800: "every week"}
	rules   = map[string]string{"change": "when anything changes", "appears": "when a word appears", "gone": "when a word is gone", "never": "never, only keep the states"}
)

// mostSnaps is how many states of one page are kept.
const mostSnaps = 300

// Edit is one line of a comparison.
type Edit struct {
	Kind string // same, add, del, skip
	Text string
}

// compare finds which lines have come and gone between two texts.
func compare(from, to string) (out []Edit, added, gone int64) {
	split := func(s string) []string {
		ls := []string{}
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				ls = append(ls, l)
			}
		}
		return ls
	}
	a, b := split(from), split(to)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	for _, l := range a[:head] {
		out = append(out, Edit{"same", l})
	}
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(x)*len(y) > 6_000_000 { // too much for a table: everything in between has changed
		for _, l := range x {
			out = append(out, Edit{"del", l})
		}
		for _, l := range y {
			out = append(out, Edit{"add", l})
		}
	} else {
		w := len(y) + 1
		t := make([]int32, (len(x)+1)*w)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else {
					t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(x) || j < len(y) {
			switch {
			case i < len(x) && j < len(y) && x[i] == y[j]:
				out = append(out, Edit{"same", x[i]})
				i++
				j++
			case j == len(y) || i < len(x) && t[(i+1)*w+j] >= t[i*w+j+1]:
				out = append(out, Edit{"del", x[i]})
				i++
			default:
				out = append(out, Edit{"add", y[j]})
				j++
			}
		}
	}
	for _, l := range a[len(a)-tail:] {
		out = append(out, Edit{"same", l})
	}
	for _, e := range out {
		switch e.Kind {
		case "add":
			added++
		case "del":
			gone++
		}
	}
	return out, added, gone
}

// near leaves out what is the same and far from any change.
func near(es []Edit) []Edit {
	keep := make([]bool, len(es))
	for i, e := range es {
		if e.Kind != "same" {
			for j := max(0, i-2); j <= min(len(es)-1, i+2); j++ {
				keep[j] = true
			}
		}
	}
	out, left := []Edit{}, int64(0)
	flush := func() {
		if left > 0 {
			out = append(out, Edit{"skip", plural(left, "line is the same", "lines are the same")})
			left = 0
		}
	}
	for i, e := range es {
		if keep[i] {
			flush()
			out = append(out, e)
		} else {
			left++
		}
	}
	flush()
	return out
}

// contains looks for a word without regard to upper and lower case.
func contains(text, word string) bool {
	fold := func(s string) string { return strings.ToLower(strings.ToUpper(strings.Join(strings.Fields(s), " "))) }
	return word != "" && strings.Contains(fold(text), fold(word))
}

// moveWatches asks for every page whose time has come. After a pause or a jump of the clock this happens once, not for every time that was missed.
func (s *service) moveWatches() {
	now := s.now()
	rs, err := s.a.DB.All("SELECT v.* FROM watches v JOIN workspaces w ON w.id=v.workspace_id AND w.status='active' WHERE v.status='active' AND v.busy=0 AND (v.next_at<=? OR v.next_at>?+v.every)", now, now)
	for _, v := range rs {
		err = s.tx(func(db store, _ func(func())) error { return s.visit(db, v) })
		if err != nil {
			break
		}
	}
	if err != nil {
		slog.Error("watches", "err", err)
	}
}

func (s *service) visit(db store, v Row) error {
	z := int64(0)
	id, _, err := s.ask(db, v.I("workspace_id"), v.I("user_id"), 0, fetching{URL: v.S("url"), Purpose: "Watch: " + v.S("name"), Want: list{"text"}, Selector: v.S("selector"), MaxAge: &z, watch: v.I("id"), crawl: 0})
	if asUser(err) {
		_, err = db.Run("UPDATE watches SET state='trouble',why=?,next_at=? WHERE id=?", err.Error(), s.now()+v.I("every"), v.I("id"))
		return err
	}
	if err != nil {
		return err
	}
	_, err = db.Run("UPDATE watches SET busy=1,call_id=?,next_at=? WHERE id=?", id, s.now()+v.I("every"), v.I("id"))
	return err
}

// watched compares what was read with the last state.
func (s *service) watched(c Row, x wire.ResultMsg) error {
	v, err := s.a.DB.One("SELECT * FROM watches WHERE id=? AND call_id=?", c.I("watch_id"), c.I("id"))
	if err != nil || v == nil {
		return err
	}
	id, ws, now := v.I("id"), v.I("workspace_id"), s.now()
	href := "/app/watches/" + v.S("id")
	why := x.Why
	switch {
	case x.Verdict == "done" && x.Status >= 400:
		why = fmt.Sprintf("The site answered with %d.", x.Status)
	case x.Verdict == "done" && x.Text == "":
		why = "There was no text in the part you chose."
	case x.Verdict == "done":
		why = ""
	}
	if why != "" {
		if _, err := s.a.DB.Run("UPDATE watches SET busy=0,state='trouble',why=? WHERE id=?", clean(why, 300), id); err != nil {
			return err
		}
		s.alarm(ws, "watch", "trouble "+v.S("id"), "The page “"+v.S("name")+"” could not be read", href)
		return nil
	}
	s.calm(ws, "watch", "trouble "+v.S("id"))
	h := platform.Hash(x.Text)
	var old Row
	var added, gone int64
	if err := s.tx(func(db store, _ func(func())) error {
		if old, err = db.One("SELECT * FROM snaps WHERE watch_id=? ORDER BY id DESC LIMIT 1", id); err != nil {
			return err
		}
		if old != nil && old.S("hash") == h {
			_, err = db.Run("UPDATE snaps SET last_at=? WHERE id=?", max(now, old.I("last_at")), old.I("id"))
		} else {
			if old != nil {
				_, added, gone = compare(old.S("text"), x.Text)
			}
			_, err = db.Insert("snaps", Row{"watch_id": id, "at": now, "last_at": now, "title": clean(x.Title, 200), "text": x.Text, "hash": h, "added": added, "gone": gone})
			if err == nil {
				_, err = db.Run("DELETE FROM snaps WHERE watch_id=? AND id NOT IN (SELECT id FROM snaps WHERE watch_id=? ORDER BY id DESC LIMIT ?)", id, id, mostSnaps)
			}
		}
		if err != nil {
			return err
		}
		_, err = db.Run("UPDATE watches SET busy=0,state='ok',why='' WHERE id=?", id)
		return err
	}); err != nil {
		return err
	}
	is, was := contains(x.Text, v.S("word")), old != nil && contains(old.S("text"), v.S("word"))
	say := ""
	switch v.S("rule") {
	case "change":
		if old != nil && added+gone > 0 {
			say = fmt.Sprintf("“%s” has changed: %d lines new, %d gone", v.S("name"), added, gone)
		}
	case "appears":
		if is && !was {
			say = "“" + v.S("word") + "” is now on the page “" + v.S("name") + "”"
		} else if !is {
			s.calm(ws, "watch", v.S("id"))
		}
	case "gone":
		if !is && (was || old == nil) {
			say = "“" + v.S("word") + "” is no longer on the page “" + v.S("name") + "”"
		} else if is {
			s.calm(ws, "watch", v.S("id"))
		}
	}
	if say != "" {
		s.calm(ws, "watch", v.S("id")) // the newest state counts
		s.alarm(ws, "watch", v.S("id"), say, href)
	}
	return nil
}

func (s *service) watchOf(ws, id int64) (Row, error) {
	return got(s.a.DB.One("SELECT * FROM watches WHERE id=? AND workspace_id=?", id, ws))
}

const week = 7 * 86400

// weekAgo picks the state that was there seven days before now, or the oldest one.
func weekAgo(snaps []Row, now int64) Row { // newest first
	for _, x := range snaps {
		if x.I("at") <= now-week {
			return x
		}
	}
	return snaps[len(snaps)-1]
}

func (s *service) watchRoutes() {
	a := s.a
	a.Member("GET /app/watches", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT v.*,(SELECT COUNT(*) FROM snaps x WHERE x.watch_id=v.id) AS states,(SELECT MAX(at) FROM snaps x WHERE x.watch_id=v.id) AS changed,(SELECT MAX(last_at) FROM snaps x WHERE x.watch_id=v.id) AS looked FROM watches v WHERE v.workspace_id=? ORDER BY v.name,v.id", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("watches", Row{"Title": "Watches", "Rows": rs, "Rhythms": rhythms, "Rules": rules})
	})
	read := func(c *ctx) (Row, error) {
		u, err := guard.Address(c.F("url"))
		if err != nil {
			return nil, userErr(err.Error())
		}
		u.Fragment = ""
		r := Row{"name": clean(c.F("name"), 60), "url": u.String(), "selector": c.F("selector"), "every": Row{"n": c.F("every")}.I("n"), "rule": c.F("rule"), "word": clean(c.F("word"), 100)}
		switch {
		case r.S("name") == "":
			return nil, userErr("Give the watch a name.")
		case rhythms[r.I("every")] == "":
			return nil, userErr("Choose how often the page is read.")
		case rules[r.S("rule")] == "":
			return nil, userErr("Choose when you want to be told.")
		case (r.S("rule") == "appears" || r.S("rule") == "gone") && r.S("word") == "":
			return nil, userErr("Write the word to look for.")
		}
		if r.S("selector") != "" {
			if _, err := page.Selector(r.S("selector")); err != nil {
				return nil, userErr(err.Error())
			}
		}
		return r, nil
	}
	a.Member("GET /app/watches/add", "editor", func(c *ctx) error {
		return c.Render("watchform", Row{"Title": "Watch a page", "R": Row{"every": int64(86400), "rule": "change"}, "Rhythms": rhythms, "Rules": rules})
	})
	a.Member("POST /app/watches", "editor", func(c *ctx) error {
		r, err := read(c)
		if err != nil {
			return err
		}
		var id int64
		if err := s.tx(func(db store, _ func(func())) error {
			if db.Int("SELECT COUNT(*) FROM watches WHERE workspace_id=?", c.WSID()) >= 200 {
				return userErr("A workspace has up to 200 watches.")
			}
			r["workspace_id"], r["user_id"], r["created_at"], r["next_at"] = c.WSID(), c.UID(), s.now(), s.now()
			id, err = db.Insert("watches", r)
			return err
		}); err != nil {
			return err
		}
		c.Audit("watch.add", r.S("name"))
		return c.Go(fmt.Sprintf("/app/watches/%d", id), "The first state is being read.")
	})
	a.Member("GET /app/watches/{id}/edit", "editor", func(c *ctx) error {
		r, err := s.watchOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return c.Render("watchform", Row{"Title": "Change a watch", "R": r, "Rhythms": rhythms, "Rules": rules})
	})
	a.Member("POST /app/watches/{id}", "editor", func(c *ctx) error {
		old, err := s.watchOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		r, err := read(c)
		if err != nil {
			return err
		}
		if err := s.tx(func(db store, _ func(func())) error {
			if r.S("url") != old.S("url") || r.S("selector") != old.S("selector") { // states of something else cannot be compared
				if _, err := db.Run("DELETE FROM snaps WHERE watch_id=?", old.I("id")); err != nil {
					return err
				}
				if _, err := db.Run("UPDATE watches SET call_id=0,busy=0,state='',next_at=? WHERE id=?", s.now(), old.I("id")); err != nil {
					return err
				}
			}
			_, err := db.Run("UPDATE watches SET name=?,url=?,selector=?,every=?,rule=?,word=? WHERE id=?", r.S("name"), r.S("url"), r.S("selector"), r.I("every"), r.S("rule"), r.S("word"), old.I("id"))
			return err
		}); err != nil {
			return err
		}
		c.Audit("watch.change", r.S("name"))
		return c.Go("/app/watches/"+old.S("id"), "Saved.")
	})
	a.Member("POST /app/watches/{id}/{do}", "editor", func(c *ctx) error {
		r, err := s.watchOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		id, to := r.I("id"), "/app/watches/"+r.S("id")
		switch c.R.PathValue("do") {
		case "now":
			if r.B("busy") {
				return userErr("The page is being read right now.")
			}
			err = s.tx(func(db store, _ func(func())) error { return s.visit(db, r) })
			s.wake()
		case "pause":
			_, err = a.DB.Run("UPDATE watches SET status='paused' WHERE id=?", id)
		case "resume":
			_, err = a.DB.Run("UPDATE watches SET status='active' WHERE id=?", id)
		case "delete":
			_, err = a.DB.Run("DELETE FROM watches WHERE id=?", id)
			s.calm(c.WSID(), "watch", r.S("id"))
			s.calm(c.WSID(), "watch", "trouble "+r.S("id"))
			to = "/app/watches"
		default:
			return platform.ErrNotFound
		}
		if err != nil {
			return err
		}
		c.Audit("watch."+c.R.PathValue("do"), r.S("name"))
		return c.Go(to, "")
	})
	type view struct {
		snaps    []Row
		from, to Row
		edits    []Edit
	}
	look := func(c *ctx) (Row, *view, error) {
		r, err := s.watchOf(c.WSID(), c.ID("id"))
		if err != nil {
			return nil, nil, err
		}
		v := &view{}
		if v.snaps, err = a.DB.All("SELECT id,at,last_at,title,added,gone FROM snaps WHERE watch_id=? ORDER BY id DESC", r.I("id")); err != nil || len(v.snaps) == 0 {
			return r, v, err
		}
		pick := func(k string, or Row) (Row, error) {
			id := or.I("id")
			if n := (Row{"n": c.F(k)}).I("n"); n > 0 {
				id = n
			}
			return got(a.DB.One("SELECT * FROM snaps WHERE id=? AND watch_id=?", id, r.I("id")))
		}
		if v.from, err = pick("from", weekAgo(v.snaps, s.now())); err != nil {
			return nil, nil, err
		}
		if v.to, err = pick("to", v.snaps[0]); err != nil {
			return nil, nil, err
		}
		if v.from.I("id") > v.to.I("id") {
			v.from, v.to = v.to, v.from
		}
		v.edits, v.to["added"], v.to["gone"] = compare(v.from.S("text"), v.to.S("text"))
		return r, v, nil
	}
	a.Member("GET /app/watches/{id}", "viewer", func(c *ctx) error {
		r, v, err := look(c)
		if err != nil {
			return err
		}
		return c.Render("watch", Row{"Title": r.S("name"), "R": r, "Snaps": v.snaps, "From": v.from, "To": v.to, "Edits": near(v.edits), "Rhythm": rhythms[r.I("every")], "Rule": rules[r.S("rule")]})
	})
	a.API("GET /api/v1/watches", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT id,name,url,selector,every,rule,word,status,state,why,next_at FROM watches WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	a.API("GET /api/v1/watches/{id}", "viewer", func(c *ctx) error {
		r, v, err := look(c)
		if err != nil {
			return err
		}
		out := Row{"id": r.I("id"), "name": r.S("name"), "url": r.S("url"), "state": r.S("state"), "why": r.S("why"), "states": v.snaps, "added": []string{}, "gone": []string{}}
		if v.to != nil {
			add, del := []string{}, []string{}
			for _, e := range v.edits {
				if e.Kind == "add" {
					add = append(add, e.Text)
				} else if e.Kind == "del" {
					del = append(del, e.Text)
				}
			}
			out["from"], out["to"], out["added"], out["gone"], out["text"] = v.from.I("id"), v.to.I("id"), add, del, v.to.S("text")
		}
		return c.JSON(200, out)
	})
}
