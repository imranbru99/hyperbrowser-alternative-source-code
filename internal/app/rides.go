package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// live is what the server keeps in memory about a session that runs.
type live struct {
	mu       sync.Mutex
	begun    time.Time // steady clock, for the bill and the limit
	before   int64     // seconds that had passed when the server started again
	clients  map[int64]*program
	had      bool // a program has been connected
	empty    time.Time
	watchers map[int64]int
	holder   int64
	heldAt   time.Time
}

func (l *live) seconds() int64 { return l.before + int64(time.Since(l.begun)/time.Second) }

func (s *service) track(r Row) *live {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.live[r.I("id")]; l != nil {
		return l
	}
	l := &live{begun: time.Now(), clients: map[int64]*program{}, watchers: map[int64]int{}, empty: time.Now()}
	if r.I("started_at") > 0 { // the clock may have been set in between, so the time is kept within what was paid
		l.before = min(max(s.now()-r.I("started_at"), max(0, r.I("minutes")-1)*60), r.I("minutes")*60+60)
	}
	s.live[r.I("id")] = l
	return l
}

func (s *service) liveOf(id int64) *live { s.mu.Lock(); defer s.mu.Unlock(); return s.live[id] }

func (s *service) wake() {
	select {
	case s.pump <- struct{}{}:
	default:
	}
}

// want is the wish of somebody who needs a browser.
type want struct {
	Purpose   string `json:"purpose"`
	Minutes   int64  `json:"minutes"`
	Sites     list   `json:"sites"`
	Width     int64  `json:"width"`
	Height    int64  `json:"height"`
	Language  string `json:"language"`
	Zone      string `json:"timezone"`
	Downloads bool   `json:"downloads"`
	Record    *bool  `json:"record"`
	Stay      bool   `json:"stay"`
	Profile   int64  `json:"profile"`
	Save      bool   `json:"save_profile"`
	URL       string `json:"url"`
	Wait      int64  `json:"wait"`
	signIn    bool   // a person signs in for a profile, which needs no purpose on the list
}

// list can be written as a text or as a list of texts.
type list []string

func (l *list) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*l = strings.Fields(strings.ReplaceAll(s, ",", " "))
		return nil
	}
	var ss []string
	err := json.Unmarshal(b, &ss)
	*l = ss
	return err
}

func badLanguage(s string) bool {
	if s == "" {
		return false
	}
	if len(s) > 60 {
		return true
	}
	return strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == ',')
	})
}

// create puts a session into the queue. Everything about it is settled here, once, and shown in its record.
func (s *service) create(db store, ws, user, key int64, w want) (int64, string, error) {
	w.Purpose = clean(w.Purpose, 80)
	if w.Purpose == "" {
		return 0, "", userErr("Say what the browser is for: “purpose” is missing.")
	}
	sites, err := guard.ParseSites(strings.Join(w.Sites, "\n"))
	if err != nil {
		return 0, "", userErr(err.Error())
	}
	most, record := int64(240), w.Record == nil || *w.Record
	rs, err := db.All("SELECT * FROM purposes WHERE workspace_id=?", ws)
	if err != nil {
		return 0, "", err
	}
	known := false
	for _, p := range rs {
		if !strings.EqualFold(p.S("name"), w.Purpose) {
			continue
		}
		known = true
		w.Purpose, most = p.S("name"), p.I("minutes")
		if ps, err := guard.ParseSites(p.S("sites")); err == nil && len(ps) > 0 {
			if len(sites) == 0 {
				sites = ps
			} else if !guard.Covers(ps, sites) {
				return 0, "", userErr("The purpose “" + p.S("name") + "” does not include all of these sites.")
			}
		}
		if w.Downloads && !p.B("downloads") {
			return 0, "", userErr("The purpose “" + p.S("name") + "” does not keep downloads.")
		}
		record = record || p.B("record")
		if w.Minutes > most {
			return 0, "", userErr(fmt.Sprintf("The purpose “%s” allows sessions of up to %s.", p.S("name"), plural(most, "minute", "minutes")))
		}
	}
	if !known && !w.signIn && s.prefs(db, ws).B("strict") {
		return 0, "", userErr("This workspace only gives browsers to purposes on its list, and “" + w.Purpose + "” is not on it.")
	}
	if w.Minutes == 0 {
		w.Minutes = min(10, most)
	}
	if w.Minutes < 1 || w.Minutes > most {
		return 0, "", userErr(fmt.Sprintf("A session lasts between 1 and %d minutes.", most))
	}
	if w.Width == 0 {
		w.Width = 1280
	}
	if w.Height == 0 {
		w.Height = 800
	}
	if w.Width < 200 || w.Width > 4000 || w.Height < 200 || w.Height > 4000 {
		return 0, "", userErr("Width and height are between 200 and 4,000.")
	}
	if badLanguage(w.Language) {
		return 0, "", userErr("Write the language as in de-DE or de-DE,en.")
	}
	if w.Zone != "" {
		if _, err := time.LoadLocation(w.Zone); err != nil || w.Zone == "Local" {
			return 0, "", userErr("Write the time zone as in Asia/Dhaka.")
		}
	}
	if w.URL != "" {
		u, err := guard.Address(w.URL)
		if err != nil {
			return 0, "", userErr(err.Error())
		}
		w.URL = u.String()
	}
	spec := wire.StartMsg{Seconds: int(w.Minutes * 60), Width: int(w.Width), Height: int(w.Height), Language: w.Language, Zone: w.Zone, Downloads: w.Downloads, Record: record, First: w.URL}
	if w.Profile > 0 {
		p, err := s.profileFor(db, ws, user, w.Profile)
		if err != nil {
			return 0, "", err
		}
		ps, err := guard.ParseSites(p.S("sites"))
		if err != nil {
			return 0, "", err
		}
		if len(sites) == 0 {
			sites = ps
		}
		spec.Profile = true
		for _, x := range ps {
			spec.JarSites = append(spec.JarSites, x.String())
		}
	}
	for _, x := range sites {
		spec.Sites = append(spec.Sites, x.String())
	}
	if db.Int("SELECT COUNT(*) FROM rides WHERE workspace_id=? AND status='queued' AND kind='session'", ws) >= 200 {
		return 0, "", userErr("200 sessions wait already. Try again when some of them have started.")
	}
	ticket := "ct_" + platform.Token(24)
	id, err := db.Insert("rides", Row{"workspace_id": ws, "purpose": w.Purpose, "key_id": key, "user_id": user, "profile_id": w.Profile, "ticket": platform.Hash(ticket), "spec": js(spec), "seconds_max": w.Minutes * 60, "record": record, "stay": w.Stay, "save": w.Save && w.Profile > 0, "created_at": s.now()})
	return id, ticket, err
}

func (s *service) dispatcher() {
	for {
		select {
		case <-s.bg.Done():
			return
		case <-s.pump:
			s.dispatch()
		}
	}
}

// dispatch gives waiting sessions to stands with room, the oldest first. Limits of the plan and of keys are checked at this moment.
func (s *service) dispatch() {
	s.turn.Lock()
	defer s.turn.Unlock()
	rs, err := s.a.DB.All("SELECT * FROM rides WHERE status='queued' ORDER BY id LIMIT 500")
	if err != nil || len(rs) == 0 {
		return
	}
	s.mu.Lock()
	ls := []*line{}
	for _, l := range s.lines {
		ls = append(ls, l)
	}
	s.mu.Unlock()
	busy, err := s.a.DB.All("SELECT stand_id,workspace_id,key_id FROM rides WHERE status IN ('starting','running')")
	if err != nil {
		return
	}
	onStand, inWS, byKey := map[int64]int64{}, map[int64]int64{}, map[int64]int64{}
	for _, b := range busy {
		onStand[b.I("stand_id")]++
		inWS[b.I("workspace_id")]++
		byKey[b.I("key_id")]++
	}
	plans, keys, closed := map[int64]int64{}, map[int64]Row{}, map[int64][]string{}
	for _, r := range rs {
		ws := r.I("workspace_id")
		var best *line
		for _, l := range ls {
			if l.ws == ws && onStand[l.id] < l.capacity && (best == nil || onStand[l.id]*best.capacity < onStand[best.id]*l.capacity) {
				best = l
			}
		}
		if best == nil {
			continue
		}
		most, ok := plans[ws]
		if !ok {
			w, _ := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
			if w == nil || w.S("status") != "active" {
				most = 0
			} else {
				most = s.a.PlanOf(w).Limits["parallel"]
			}
			plans[ws] = most
		}
		if most >= 0 && inWS[ws] >= most {
			continue
		}
		if k := r.I("key_id"); k > 0 {
			lim, ok := keys[k]
			if !ok {
				lim, _ = s.a.DB.One("SELECT l.parallel,l.minutes,(SELECT COALESCE(SUM(minutes),0) FROM rides WHERE key_id=l.key_id AND created_at>=?) AS used FROM keylimits l WHERE l.key_id=?", monthStart(s.now()), k)
				if lim == nil {
					lim = Row{}
				}
				keys[k] = lim
			}
			if n := lim.I("parallel"); n > 0 && byKey[k] >= n {
				continue
			}
			if n := lim.I("minutes"); n > 0 && lim.I("used") >= n {
				s.finish(r.I("id"), wire.EndedMsg{Status: "failed", Why: "The key has used up its browser minutes for this month."})
				continue
			}
		}
		if _, ok := closed[ws]; !ok {
			closed[ws] = s.closedFor(ws)
		}
		if r.I("call_id") > 0 && !s.mayFetch(r) {
			continue
		}
		begun, err := s.begin(r, best, closed[ws])
		if err != nil {
			if !asUser(err) {
				slog.Error("start of a session", "id", r.I("id"), "err", err)
				continue
			}
			s.finish(r.I("id"), wire.EndedMsg{Status: "failed", Why: err.Error()})
			continue
		}
		if begun {
			onStand[best.id]++
			inWS[ws]++
			byKey[r.I("key_id")]++
		}
	}
}

func monthStart(now int64) int64 {
	t := time.Unix(now, 0).UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()
}

// closedFor lists the sites no browser of a workspace may open: its own rules and those of the whole installation.
func (s *service) closedFor(ws int64) []string {
	rs, _ := s.a.DB.All("SELECT site FROM siterules WHERE workspace_id=? AND rule='closed' UNION SELECT site FROM shut", ws)
	out := []string{}
	for _, r := range rs {
		out = append(out, r.S("site"))
	}
	return out
}

// begin starts one session on a stand. It reports false when the session has to wait on.
func (s *service) begin(r Row, l *line, closed []string) (bool, error) {
	id := r.I("id")
	spec := unjs[wire.StartMsg](r.S("spec"))
	spec.Closed, spec.About = closed, s.a.Cfg.BaseURL+"/robot"
	if len(closed) > 100 {
		spec.Closed = nil
		return false, userErr("More than 100 sites are closed. Shorten the list.")
	}
	if p := r.I("profile_id"); p > 0 {
		pr, err := s.profileFor(s.a.DB, r.I("workspace_id"), r.I("user_id"), p)
		if err != nil {
			return false, err
		}
		n, err := s.a.DB.Changed("UPDATE profiles SET lent=?,used_at=? WHERE id=? AND lent=0", id, s.now(), p)
		if err != nil || n == 0 {
			return false, err
		}
		spec.Jar = unjs[[]wire.Cookie](s.a.Open(pr.S("jar")))
	}
	back := func() {
		if p := r.I("profile_id"); p > 0 {
			_, _ = s.a.DB.Run("UPDATE profiles SET lent=0 WHERE id=? AND lent=?", p, id)
		}
	}
	if err := s.a.Spend(r.I("workspace_id"), "minutes", 1); err != nil {
		back()
		return false, err
	}
	n, err := s.a.DB.Changed("UPDATE rides SET status='starting',stand_id=?,started_at=?,minutes=1 WHERE id=? AND status='queued'", l.id, s.now(), id)
	if err != nil || n == 0 {
		back()
		return false, err
	}
	s.track(Row{"id": id})
	if !l.send(wire.Pack(wire.Start, id, 0, spec)) {
		s.finish(id, wire.EndedMsg{Status: "lost", Why: "The line to the machine broke at the start."})
		return false, nil
	}
	s.changed(r)
	return true, nil
}

func (s *service) changed(r Row) {
	s.a.Hub.Publish(fmt.Sprintf("ride:%d", r.I("id")), "state", Row{})
	s.moved(r.I("workspace_id"))
}

// finish ends a session once, whoever says so first.
func (s *service) finish(id int64, e wire.EndedMsg) {
	r, err := s.a.DB.One("SELECT * FROM rides WHERE id=?", id)
	if err != nil || r == nil || r.I("ended_at") > 0 {
		return
	}
	if !slices.Contains([]string{"done", "failed", "expired", "lost", "stopped"}, e.Status) {
		e.Status = "failed"
	}
	s.mu.Lock()
	l := s.live[id]
	s.mu.Unlock()
	secs := int64(0)
	if l != nil && r.I("started_at") > 0 {
		secs = l.seconds()
		l.mu.Lock()
		if l.holder > 0 {
			_, _ = s.a.DB.Run("UPDATE rides SET person_seconds=person_seconds+? WHERE id=?", int64(time.Since(l.heldAt)/time.Second), id)
			l.holder = 0
		}
		l.mu.Unlock()
	}
	n, err := s.a.DB.Changed("UPDATE rides SET status=?,why=?,ended_at=MAX(?,created_at,started_at),seconds=?,requests=?,blocked=?,bytes=?,memory=?,held_by=0,ticket='' WHERE id=? AND ended_at=0", e.Status, clean(e.Why, 300), s.now(), secs, e.Requests, e.Blocked, e.Bytes, e.Memory, id)
	if err != nil {
		slog.Error("end of a session", "id", id, "err", err)
		return
	}
	if n == 0 {
		return
	}
	if p := r.I("profile_id"); p > 0 && r.I("started_at") > 0 {
		s.giveBack(r, e)
	}
	_, _ = s.a.DB.Run("UPDATE asks SET status='closed' WHERE ride_id=? AND status='open'", id)
	s.mu.Lock()
	delete(s.live, id)
	waiting := s.done[id]
	delete(s.done, id)
	s.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		for _, p := range l.clients {
			p.end(e.Why)
		}
		l.mu.Unlock()
	}
	for _, c := range waiting {
		close(c)
	}
	if c := r.I("call_id"); c > 0 {
		s.callEnded(c, e)
	}
	s.changed(r)
	s.wake()
}

// after returns a channel that closes when the session has ended.
func (s *service) after(id int64) <-chan struct{} {
	c := make(chan struct{})
	s.mu.Lock()
	s.done[id] = append(s.done[id], c)
	s.mu.Unlock()
	if s.a.DB.Int("SELECT ended_at FROM rides WHERE id=?", id) > 0 {
		s.mu.Lock()
		for i, x := range s.done[id] {
			if x == c {
				s.done[id] = append(s.done[id][:i:i], s.done[id][i+1:]...)
				close(c)
				break
			}
		}
		if len(s.done[id]) == 0 {
			delete(s.done, id)
		}
		s.mu.Unlock()
	}
	return c
}

// heard takes a message from a stand. A stand can only speak about sessions that were given to it.
func (s *service) heard(l *line, m wire.Msg) error {
	if m.T == wire.Answer { // the most frequent one, without a look into the database
		v := s.liveOf(m.S)
		if v == nil {
			return nil
		}
		v.mu.Lock()
		p := v.clients[m.C]
		v.mu.Unlock()
		if p != nil && p.stand == l.id {
			p.give(m.D)
		}
		return nil
	}
	r, err := s.a.DB.One("SELECT * FROM rides WHERE id=? AND stand_id=? AND status IN ('starting','running')", m.S, l.id)
	if err != nil || r == nil {
		return err
	}
	switch m.T {
	case wire.Started:
		_, err = s.a.DB.Run("UPDATE rides SET status='running' WHERE id=? AND status='starting'", m.S)
		s.changed(r)
		return err
	case wire.Ended:
		var e wire.EndedMsg
		if json.Unmarshal(m.D, &e) == nil {
			s.finish(m.S, e)
		}
	case wire.Events:
		var es []wire.Event
		if json.Unmarshal(m.D, &es) != nil {
			return nil
		}
		return s.keepLines(r, es)
	case wire.Frame:
		var f wire.FrameMsg
		if json.Unmarshal(m.D, &f) != nil {
			return nil
		}
		return s.keepFrame(r, f)
	case wire.Download:
		var f wire.FileMsg
		if json.Unmarshal(m.D, &f) != nil {
			return nil
		}
		return s.keepFile(r, f.Name, f.Data, "down")
	case wire.Result:
		var x wire.ResultMsg
		if json.Unmarshal(m.D, &x) != nil || r.I("call_id") == 0 {
			return nil
		}
		return s.callResult(r, x)
	case wire.Shut:
		if v := s.liveOf(m.S); v != nil {
			v.mu.Lock()
			p := v.clients[m.C]
			v.mu.Unlock()
			if p != nil {
				p.end("The browser did not take this connection.")
			}
		}
	}
	return nil
}

// tick runs every second: bills minutes, ends what is over, moves crawls and watches on.
func (s *service) tick() {
	rs, err := s.a.DB.All("SELECT * FROM rides WHERE status IN ('starting','running')")
	if err != nil {
		return
	}
	for _, r := range rs {
		id := r.I("id")
		v := s.track(r)
		secs := v.seconds()
		s.mu.Lock()
		since, away := s.away[r.I("stand_id")]
		on := s.lines[r.I("stand_id")] != nil
		s.mu.Unlock()
		switch {
		case !on && (!away || time.Since(since) > 45*time.Second):
			s.finish(id, wire.EndedMsg{Status: "lost", Why: "The machine was not heard for 45 seconds."})
			continue
		case secs > r.I("seconds_max")+30: // the stand ends it by itself; this is for one that does not
			s.tell(r, wire.Stop, 0, wire.EndedMsg{Status: "expired", Why: "The time of the session was used up."})
			s.finish(id, wire.EndedMsg{Status: "expired", Why: "The time of the session was used up."})
			continue
		case r.S("status") == "starting" && secs > 60:
			s.tell(r, wire.Stop, 0, wire.EndedMsg{Status: "failed", Why: "The browser did not start within a minute."})
			s.finish(id, wire.EndedMsg{Status: "failed", Why: "The browser did not start within a minute."})
			continue
		}
		if need := min(secs/60+1, (r.I("seconds_max")+59)/60); need > r.I("minutes") {
			if err := s.a.Spend(r.I("workspace_id"), "minutes", need-r.I("minutes")); err != nil {
				s.stop(r, "failed", "The browser minutes of the plan are used up.")
				continue
			}
			_, _ = s.a.DB.Run("UPDATE rides SET minutes=? WHERE id=?", need, id)
		}
		v.mu.Lock()
		idle := v.had && len(v.clients) == 0 && time.Since(v.empty) > 10*time.Second && v.holder == 0
		long := v.holder > 0 && time.Since(v.heldAt) > holdLimit
		v.mu.Unlock()
		if long {
			_ = s.release(r)
		}
		if idle && !r.B("stay") && s.a.DB.Int("SELECT COUNT(*) FROM asks WHERE ride_id=? AND status='open'", id) == 0 {
			s.stop(r, "done", "The program disconnected.")
		}
	}
	s.moveCrawls()
	s.moveWatches()
	s.wake()
}

// stop asks the stand to close a browser. The cookies of a profile come back with its answer.
func (s *service) stop(r Row, status, why string) {
	if r.S("status") == "queued" || !s.tell(r, wire.Stop, 0, wire.EndedMsg{Status: status, Why: why}) {
		s.finish(r.I("id"), wire.EndedMsg{Status: status, Why: why})
		return
	}
	id := r.I("id")
	time.AfterFunc(20*time.Second, func() { s.finish(id, wire.EndedMsg{Status: status, Why: why}) })
}

func rideOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT r.*,s.name AS stand,k.name AS key_name,p.name AS profile FROM rides r LEFT JOIN stands s ON s.id=r.stand_id LEFT JOIN api_keys k ON k.id=r.key_id LEFT JOIN profiles p ON p.id=r.profile_id WHERE r.id=? AND r.workspace_id=?", id, ws))
}

func (s *service) keyOf(c *ctx) int64 {
	k, _ := strings.CutPrefix(c.R.Header.Get("Authorization"), "Bearer ")
	return s.a.DB.Int("SELECT id FROM api_keys WHERE hash=?", platform.Hash(k))
}

func (s *service) wsBase() string { return "ws" + strings.TrimPrefix(s.a.Cfg.BaseURL, "http") }

// public is a session as the API shows it.
func (s *service) publicRide(r Row) Row {
	spec := unjs[wire.StartMsg](r.S("spec"))
	if spec.Sites == nil {
		spec.Sites = []string{}
	}
	return Row{"id": r.I("id"), "kind": r.S("kind"), "purpose": r.S("purpose"), "status": r.S("status"), "why": r.S("why"), "machine": r.S("stand"), "profile": r.I("profile_id"), "sites": spec.Sites, "width": spec.Width, "height": spec.Height, "language": spec.Language, "timezone": spec.Zone, "downloads": spec.Downloads, "recorded": r.B("record"),
		"person": r.I("held_by") > 0, "minutes": r.I("minutes"), "seconds": r.I("seconds"), "requests": r.I("requests"), "blocked": r.I("blocked"), "pictures": r.I("frames"), "created_at": r.I("created_at"), "started_at": r.I("started_at"), "ended_at": r.I("ended_at"), "connect": s.wsBase() + "/connect/" + r.S("id"), "page": s.a.Cfg.BaseURL + "/app/sessions/" + r.S("id")}
}

// waitFor waits until a session has left the queue, or the time is over.
func (s *service) waitFor(x context.Context, id int64, d time.Duration) (Row, error) {
	end := time.Now().Add(d)
	for {
		r, err := s.a.DB.One("SELECT * FROM rides WHERE id=?", id)
		if err != nil || r == nil {
			return r, err
		}
		if st := r.S("status"); st != "queued" && st != "starting" || time.Now().After(end) {
			return r, nil
		}
		select {
		case <-x.Done():
			return r, nil
		case <-time.After(60 * time.Millisecond):
		}
	}
}

func body(c *ctx, v any) error {
	d := json.NewDecoder(c.R.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		w := err.Error()
		if strings.HasPrefix(w, "json: unknown field ") {
			return userErr("There is no field " + clean(strings.TrimPrefix(w, "json: unknown field "), 60) + ".")
		}
		return userErr("The request has to be JSON with the fields from the documentation.")
	}
	return nil
}

var states = []string{"queued", "running", "done", "failed", "expired", "lost", "stopped"}

func (s *service) listRides(ws int64, status, q string, page int64) ([]Row, int64, error) {
	where, args := "r.workspace_id=? AND r.kind='session'", []any{ws}
	if slices.Contains(states, status) {
		if status == "running" {
			where += " AND r.status IN ('starting','running')"
		} else {
			where += " AND r.status=?"
			args = append(args, status)
		}
	}
	if q = clean(q, 80); q != "" {
		where += " AND (instr(lower(r.purpose),lower(?))>0 OR CAST(r.id AS TEXT)=?)"
		args = append(args, q, q)
	}
	n := s.a.DB.Int("SELECT COUNT(*) FROM rides r WHERE "+where, args...)
	rs, err := s.a.DB.All("SELECT r.*,s.name AS stand,k.name AS key_name FROM rides r LEFT JOIN stands s ON s.id=r.stand_id LEFT JOIN api_keys k ON k.id=r.key_id WHERE "+where+" ORDER BY r.id DESC LIMIT 30 OFFSET ?", append(args, (page-1)*30)...)
	return rs, n, err
}

// older is the number of the next page, or 0.
func older(p int64, more bool) int64 {
	if more {
		return p + 1
	}
	return 0
}

func (s *service) rideRoutes() {
	a := s.a
	page := func(c *ctx) int64 { return min(max(1, Row{"n": c.F("page")}.I("n")), 1e6) }
	a.Member("GET /app/sessions", "viewer", func(c *ctx) error {
		p := page(c)
		rs, n, err := s.listRides(c.WSID(), c.F("status"), c.F("q"), p)
		if err != nil {
			return err
		}
		return c.Render("sessions", Row{"Title": "Sessions", "Rows": rs, "Total": n, "Status": c.F("status"), "States": states, "Q": c.F("q"), "Newer": p - 1, "Older": older(p, n > p*30), "Names": s.names(c.WSID())})
	})
	a.Member("GET /app/sessions/start", "editor", func(c *ctx) error {
		ps, err := a.DB.All("SELECT * FROM purposes WHERE workspace_id=? ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		pr, err := s.usable(c.WSID(), c.UID())
		if err != nil {
			return err
		}
		return c.Render("sessionstart", Row{"Title": "Start a session", "Purposes": ps, "Profiles": pr, "Address": c.F("url"), "Profile": c.F("profile")})
	})
	a.Member("POST /app/sessions", "editor", func(c *ctx) error {
		num := func(k string) int64 { return Row{"n": c.F(k)}.I("n") }
		rec := c.F("record") == "1"
		w := want{Purpose: c.F("purpose"), Minutes: num("minutes"), Sites: strings.Fields(strings.ReplaceAll(c.F("sites"), ",", " ")), Width: num("width"), Height: num("height"), Language: c.F("language"), Zone: c.F("timezone"), Downloads: c.F("downloads") == "1", Record: &rec, Stay: true, Profile: num("profile"), Save: c.F("save_profile") == "1", URL: c.F("url")}
		var id int64
		if err := s.tx(func(db store, _ func(func())) (err error) {
			id, _, err = s.create(db, c.WSID(), c.UID(), 0, w)
			return err
		}); err != nil {
			return err
		}
		c.Audit("session.start", fmt.Sprintf("#%d %s", id, clean(w.Purpose, 80)))
		s.wake()
		return c.Go(fmt.Sprintf("/app/sessions/%d", id), "")
	})
	a.API("POST /api/v1/sessions", "editor", func(c *ctx) error {
		var w want
		if err := body(c, &w); err != nil {
			return err
		}
		var id int64
		var ticket string
		if err := s.tx(func(db store, _ func(func())) (err error) {
			id, ticket, err = s.create(db, c.WSID(), c.UID(), s.keyOf(c), w)
			return err
		}); err != nil {
			return err
		}
		s.wake()
		if w.Wait > 0 {
			if _, err := s.waitFor(c.R.Context(), id, time.Duration(min(w.Wait, 60))*time.Second); err != nil {
				return err
			}
		}
		r, err := rideOf(a.DB, c.WSID(), id)
		if err != nil {
			return err
		}
		out := s.publicRide(r)
		out["ticket_url"] = s.wsBase() + "/connect/" + ticket
		return c.JSON(201, out)
	})
	a.API("GET /api/v1/sessions", "viewer", func(c *ctx) error {
		p := page(c)
		rs, n, err := s.listRides(c.WSID(), c.F("status"), c.F("q"), p)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, s.publicRide(r))
		}
		return c.JSON(200, Row{"data": out, "total": n, "page": p})
	})
	a.API("GET /api/v1/sessions/{id}", "viewer", func(c *ctx) error {
		r, err := rideOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, s.publicRide(r))
	})
	end := func(c *ctx) (Row, error) {
		r, err := rideOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return nil, err
		}
		if r.I("ended_at") > 0 {
			return r, userErr("This session has ended already.")
		}
		s.stop(r, "stopped", "Stopped by "+c.User.S("name")+".")
		return r, nil
	}
	a.Member("POST /app/sessions/{id}/stop", "editor", func(c *ctx) error {
		r, err := end(c)
		if err != nil {
			return err
		}
		c.Audit("session.stop", "#"+r.S("id"))
		w, stop := context.WithTimeout(c.R.Context(), 6*time.Second)
		defer stop()
		select {
		case <-s.after(r.I("id")):
		case <-w.Done():
		}
		return c.Go("/app/sessions/"+r.S("id"), "The browser was closed.")
	})
	a.API("POST /api/v1/sessions/{id}/stop", "editor", func(c *ctx) error {
		r, err := end(c)
		if err != nil {
			return err
		}
		w, stop := context.WithTimeout(c.R.Context(), 15*time.Second)
		defer stop()
		select {
		case <-s.after(r.I("id")):
		case <-w.Done():
		}
		if r, err = rideOf(a.DB, c.WSID(), r.I("id")); err != nil {
			return err
		}
		return c.JSON(200, s.publicRide(r))
	})
}
