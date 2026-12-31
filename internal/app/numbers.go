package app

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
)

// alarm is raised once and stays until its reason is gone or somebody has seen to it.
func (s *service) alarm(ws int64, kind, name, text, href string) {
	n, err := s.a.DB.Changed("INSERT OR IGNORE INTO alarms(workspace_id,kind,name,text,href,created_at) VALUES(?,?,?,?,?,?)", ws, kind, name, clean(text, 200), href, s.now())
	if err != nil {
		slog.Error("alarm", "err", err)
		return
	}
	if n == 0 {
		return
	}
	s.a.NotifyWorkspace(ws, "editor", clean(text, 200), href)
	if s.prefs(s.a.DB, ws).B("mail") {
		rs, _ := s.a.DB.All("SELECT u.email FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND m.role IN ('owner','manager')", ws)
		for _, r := range rs {
			s.a.Mail(r.S("email"), s.a.Brand.Name+": "+clean(text, 120), clean(text, 200)+"\n\n"+s.a.Cfg.BaseURL+href)
		}
	}
	s.moved(ws)
}

func (s *service) calm(ws int64, kind, name string) {
	_, _ = s.a.DB.Run("UPDATE alarms SET ended_at=MAX(?,created_at) WHERE workspace_id=? AND kind=? AND name=? AND ended_at=0", s.now(), ws, kind, name)
}

// look checks every 20 seconds whether something needs a person.
func (s *service) look() {
	now := s.now()
	rs, err := s.a.DB.All("SELECT k.id,k.name,k.workspace_id,k.seen_at FROM stands k JOIN workspaces w ON w.id=k.workspace_id AND w.status='active' WHERE k.status='active' AND k.seen_at>0")
	if err != nil {
		return
	}
	for _, r := range rs {
		s.mu.Lock()
		on := s.lines[r.I("id")] != nil
		since, away := s.away[r.I("id")]
		s.mu.Unlock()
		switch {
		case on:
			s.calm(r.I("workspace_id"), "machine", r.S("id"))
		case !away || time.Since(since) > 2*time.Minute:
			s.alarm(r.I("workspace_id"), "machine", r.S("id"), "The machine “"+r.S("name")+"” is not connected", "/app/machines")
		}
	}
	ws, err := s.a.DB.All("SELECT w.id,COALESCE(p.queue_minutes,5) AS queue,COALESCE(p.budget,0) AS budget,COALESCE(p.price,0) AS price FROM workspaces w LEFT JOIN prefs p ON p.workspace_id=w.id WHERE w.status='active'")
	if err != nil {
		return
	}
	for _, w := range ws {
		id := w.I("id")
		if n := s.a.DB.Int("SELECT COUNT(*) FROM rides WHERE workspace_id=? AND kind='session' AND status='queued' AND created_at<?-?*60", id, now, w.I("queue")); n > 0 {
			s.alarm(id, "queue", "", fmt.Sprintf("Programs wait longer than %s for a browser", plural(w.I("queue"), "minute", "minutes")), "/app/sessions?status=queued")
		} else {
			s.calm(id, "queue", "")
		}
		last, err := s.a.DB.All("SELECT status FROM rides WHERE workspace_id=? AND ended_at>?-3600 AND started_at>0 ORDER BY id DESC LIMIT 10", id, now)
		if err != nil {
			continue
		}
		bad := 0
		for _, r := range last {
			if st := r.S("status"); st == "failed" || st == "lost" {
				bad++
			}
		}
		if len(last) >= 4 && bad*2 >= len(last) {
			s.alarm(id, "failures", "", fmt.Sprintf("%d of the last %d browsers failed", bad, len(last)), "/app/sessions?status=failed")
		} else {
			s.calm(id, "failures", "")
		}
		if b := w.I("budget"); b > 0 {
			spent := s.a.DB.Int("SELECT COALESCE(SUM(minutes),0) FROM rides WHERE workspace_id=? AND created_at>=?", id, monthStart(now)) * w.I("price") / 100
			if spent >= b*80/100 {
				s.alarm(id, "budget", time.Unix(now, 0).UTC().Format("2006-01"), "Browser minutes have cost 80 % of the budget of this month", "/app/numbers")
			}
		}
	}
	// questions that nobody has answered for ten minutes
	qs, err := s.a.DB.All("SELECT id,workspace_id,ride_id FROM asks WHERE status='open' AND created_at<?-600", now)
	if err != nil {
		return
	}
	for _, q := range qs {
		s.alarm(q.I("workspace_id"), "question", q.S("id"), "A program has been waiting for an answer for ten minutes", "/app/sessions/"+q.S("ride_id"))
	}
	_, _ = s.a.DB.Run("UPDATE alarms SET ended_at=MAX(?,created_at) WHERE kind='question' AND ended_at=0 AND NOT EXISTS(SELECT 1 FROM asks q WHERE CAST(q.id AS TEXT)=alarms.name AND q.status='open')", now)
}

// cost is what minutes cost. The price is in cents for 100 minutes, so that small prices can be written.
func cost(minutes, price int64) int64 { return minutes * price / 100 }

func (s *service) numberRoutes() {
	a := s.a
	month := func(c *ctx) (time.Time, error) {
		t := time.Unix(monthStart(s.now()), 0).UTC()
		if v := c.F("month"); v != "" {
			x, err := time.Parse("2006-01", v)
			if err != nil || x.Year() < 2000 || x.Year() > 2200 {
				return t, userErr("Write the month as in 2027-03.")
			}
			t = x
		}
		return t, nil
	}
	const in = " FROM rides r %s WHERE r.workspace_id=? AND r.started_at>0 AND r.created_at>=? AND r.created_at<? GROUP BY 1 ORDER BY minutes DESC,1 LIMIT 200"
	const sums = "COUNT(*) AS n,SUM(r.minutes) AS minutes,SUM(r.person_seconds) AS person,SUM(r.status IN ('failed','lost')) AS bad,SUM(r.requests) AS requests,SUM(r.bytes) AS bytes"
	groups := []struct{ key, title, sel, join string }{
		{"purpose", "Purpose", "r.purpose", ""},
		{"key", "Key or person", "CASE WHEN r.key_id>0 THEN 'Key: '||COALESCE(k.name,'deleted') ELSE COALESCE(u.name,'?') END", "LEFT JOIN api_keys k ON k.id=r.key_id LEFT JOIN users u ON u.id=r.user_id"},
		{"machine", "Machine", "COALESCE(s.name,'–')", "LEFT JOIN stands s ON s.id=r.stand_id"},
	}
	by := func(ws int64, t time.Time, i int) ([]Row, error) {
		g := groups[i]
		rs, err := a.DB.All("SELECT "+g.sel+" AS name,"+sums+fmt.Sprintf(in, g.join), ws, t.Unix(), t.AddDate(0, 1, 0).Unix())
		p := s.prefs(a.DB, ws).I("price")
		for _, r := range rs {
			r["cost"] = cost(r.I("minutes"), p)
		}
		return rs, err
	}
	a.Member("GET /app/numbers", "viewer", func(c *ctx) error {
		t, err := month(c)
		if err != nil {
			return err
		}
		type part struct {
			Key, Title string
			Rows       []Row
			Most       int64
		}
		parts := []part{}
		for i, g := range groups {
			rs, err := by(c.WSID(), t, i)
			if err != nil {
				return err
			}
			p := part{Key: g.key, Title: g.title, Rows: rs, Most: 1}
			for _, r := range rs {
				p.Most = max(p.Most, r.I("minutes"))
			}
			parts = append(parts, p)
		}
		sum, err := a.DB.One("SELECT COUNT(*) AS n,COALESCE(SUM(minutes),0) AS minutes,COALESCE(SUM(person_seconds),0)/60 AS person,COALESCE(SUM(status IN ('failed','lost')),0) AS bad,COALESCE(MAX(memory),0) AS memory,CAST(COALESCE(AVG(started_at-created_at),0) AS INTEGER) AS wait FROM rides WHERE workspace_id=? AND started_at>0 AND created_at>=? AND created_at<?", c.WSID(), t.Unix(), t.AddDate(0, 1, 0).Unix())
		if err != nil {
			return err
		}
		p := s.prefs(a.DB, c.WSID())
		tokens := a.DB.Int("SELECT COALESCE(SUM(tokens),0) FROM calls WHERE workspace_id=? AND created_at>=? AND created_at<?", c.WSID(), t.Unix(), t.AddDate(0, 1, 0).Unix())
		return c.Render("numbers", Row{"Title": "Costs", "Parts": parts, "Sum": sum, "Cost": cost(sum.I("minutes"), p.I("price")), "Prefs": p, "Month": t.Format("January 2006"), "Now": t.Format("2006-01"), "Before": t.AddDate(0, -1, 0).Format("2006-01"), "After": t.AddDate(0, 1, 0).Format("2006-01"), "Tokens": tokens, "Wait": sum.I("wait")})
	})
	a.Member("GET /app/numbers/{by}", "viewer", func(c *ctx) error {
		t, err := month(c)
		if err != nil {
			return err
		}
		for i, g := range groups {
			if c.R.PathValue("by") != g.key+".csv" {
				continue
			}
			rs, err := by(c.WSID(), t, i)
			if err != nil {
				return err
			}
			rows := [][]string{}
			for _, r := range rs {
				rows = append(rows, []string{r.S("name"), r.S("n"), r.S("minutes"), fmt.Sprintf("%.2f", float64(r.I("cost"))/100), r.S("bad"), r.S("person"), r.S("requests"), r.S("bytes")})
			}
			c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
			c.W.Header().Set("Content-Disposition", `attachment; filename="browser-minutes-`+g.key+"-"+t.Format("2006-01")+`.csv"`)
			return table(c.W, []string{g.key, "browsers", "minutes", "cost", "failed", "seconds with a person", "requests", "bytes"}, rows)
		}
		return platform.ErrNotFound
	})
	a.Member("GET /app/limits", "viewer", func(c *ctx) error {
		ks, err := a.DB.All("SELECT k.id,k.name,k.role,COALESCE(l.parallel,0) AS parallel,COALESCE(l.minutes,0) AS minutes,(SELECT COALESCE(SUM(minutes),0) FROM rides r WHERE r.key_id=k.id AND r.created_at>=?) AS used,(SELECT COUNT(*) FROM rides r WHERE r.key_id=k.id AND r.status IN ('starting','running')) AS now FROM api_keys k LEFT JOIN keylimits l ON l.key_id=k.id WHERE k.workspace_id=? ORDER BY k.name,k.id", monthStart(s.now()), c.WSID())
		if err != nil {
			return err
		}
		return c.Render("limits", Row{"Title": "Limits", "Keys": ks, "Prefs": s.prefs(a.DB, c.WSID()), "Parallel": a.PlanOf(c.WS).Limits["parallel"], "Minutes": a.PlanOf(c.WS).Limits["minutes"], "Used": a.Used(c.WSID(), "minutes"), "Budget": s.prefs(a.DB, c.WSID()).I("budget") / 100})
	})
	a.Member("POST /app/limits", "manager", func(c *ctx) error {
		num := func(k string, lo, hi int64, what string) (int64, error) {
			v := strings.TrimSpace(c.F(k))
			n := Row{"n": v}.I("n")
			if v != fmt.Sprint(n) || n < lo || n > hi {
				return 0, userErr(fmt.Sprintf("%s: a whole number between %s and %s.", what, platform.Big(lo), platform.Big(hi)))
			}
			return n, nil
		}
		price, err := num("price", 0, 1000000, "Price of 100 minutes in cents")
		if err != nil {
			return err
		}
		budget, err := num("budget", 0, 1000000, "Budget")
		if err != nil {
			return err
		}
		days, err := num("keep_days", 1, 365, "Days to keep recordings")
		if err != nil {
			return err
		}
		queue, err := num("queue_minutes", 1, 1440, "Minutes in the queue")
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("INSERT INTO prefs(workspace_id,price,budget,keep_days,queue_minutes,strict,mail) VALUES(?,?,?,?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET price=excluded.price,budget=excluded.budget,keep_days=excluded.keep_days,queue_minutes=excluded.queue_minutes,strict=excluded.strict,mail=excluded.mail", c.WSID(), price, budget*100, days, queue, c.F("strict") == "1", c.F("mail") == "1"); err != nil {
			return err
		}
		c.Audit("limits.change", "")
		return c.Go("/app/limits", "Saved.")
	})
	a.Member("POST /app/limits/{key}", "manager", func(c *ctx) error {
		k, err := got(a.DB.One("SELECT * FROM api_keys WHERE id=? AND workspace_id=?", c.ID("key"), c.WSID()))
		if err != nil {
			return err
		}
		p, m := Row{"n": c.F("parallel")}.I("n"), Row{"n": c.F("minutes")}.I("n")
		if p < 0 || p > 1000 || m < 0 || m > 10_000_000 {
			return userErr("Write whole numbers. 0 means that the key has no limit of its own.")
		}
		if _, err := a.DB.Run("INSERT INTO keylimits(key_id,workspace_id,parallel,minutes) VALUES(?,?,?,?) ON CONFLICT(key_id) DO UPDATE SET parallel=excluded.parallel,minutes=excluded.minutes", k.I("id"), c.WSID(), p, m); err != nil {
			return err
		}
		c.Audit("limits.key", k.S("name"))
		s.wake()
		return c.Go("/app/limits", "Saved.")
	})
	a.Member("GET /app/alarms", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT * FROM alarms WHERE workspace_id=? ORDER BY ended_at>0,id DESC LIMIT 200", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("alarms", Row{"Title": "Alarms", "Rows": rs, "Names": s.names(c.WSID())})
	})
	a.Member("POST /app/alarms/{id}/seen", "editor", func(c *ctx) error {
		n, err := a.DB.Changed("UPDATE alarms SET ended_at=MAX(?,created_at),user_id=? WHERE id=? AND workspace_id=? AND ended_at=0", s.now(), c.UID(), c.ID("id"), c.WSID())
		if err != nil {
			return err
		}
		if n == 0 {
			return platform.ErrNotFound
		}
		to := "/app/alarms"
		if c.F("to") == "waiting" {
			to = "/app/waiting"
		}
		return c.Go(to, "Seen to.")
	})
	a.API("GET /api/v1/alarms", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT id,kind,text,href AS page,created_at,ended_at FROM alarms WHERE workspace_id=? ORDER BY ended_at>0,id DESC LIMIT 200", c.WSID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	// sites that are closed for the whole installation
	a.Staff("GET /admin/closed", "admin", func(c *ctx) error {
		rs, err := a.DB.All("SELECT * FROM shut ORDER BY site")
		if err != nil {
			return err
		}
		sts, err := a.DB.All("SELECT k.name,k.chrome,k.system,k.capacity,k.seen_at,k.id,w.name AS workspace,(SELECT COUNT(*) FROM rides r WHERE r.stand_id=k.id AND r.status IN ('starting','running')) AS busy FROM stands k JOIN workspaces w ON w.id=k.workspace_id WHERE k.status='active' ORDER BY w.name,k.name LIMIT 500")
		if err != nil {
			return err
		}
		for _, r := range sts {
			r["on"] = s.lineOf(r.I("id")) != nil
		}
		return c.Render("admin_closed", Row{"Title": "Browsers", "Rows": rs, "Stands": sts})
	})
	a.Staff("POST /admin/closed", "admin", func(c *ctx) error {
		x, err := guard.ParseSite(c.F("site"))
		if err != nil {
			return userErr(err.Error())
		}
		if a.DB.Int("SELECT COUNT(*) FROM shut") >= 50 {
			return userErr("At most 50 sites are closed for everybody.")
		}
		if _, err := a.DB.Run("INSERT INTO shut(site,why,created_at) VALUES(?,?,?) ON CONFLICT(site) DO UPDATE SET why=excluded.why", x.String(), clean(c.F("why"), 200), s.now()); err != nil {
			return err
		}
		c.Audit("closed.add", x.String())
		return c.Go("/admin/closed", "Closed for every browser that starts from now on.")
	})
	a.Staff("POST /admin/closed/open", "admin", func(c *ctx) error {
		if _, err := a.DB.Run("DELETE FROM shut WHERE site=?", c.F("site")); err != nil {
			return err
		}
		c.Audit("closed.remove", clean(c.F("site"), 100))
		return c.Go("/admin/closed", "Open again.")
	})
}

// today is the first page of the panel.
func (s *service) today(c *ctx) (string, Row, error) {
	a, ws, now := s.a, c.WSID(), s.now()
	stands, err := s.stands(ws)
	if err != nil {
		return "", nil, err
	}
	queue, err := a.DB.All("SELECT id,purpose,kind,created_at FROM rides WHERE workspace_id=? AND status='queued' ORDER BY id LIMIT 8", ws)
	if err != nil {
		return "", nil, err
	}
	asks, err := a.DB.All("SELECT q.*,r.purpose FROM asks q JOIN rides r ON r.id=q.ride_id WHERE q.workspace_id=? AND q.status='open' ORDER BY q.id LIMIT 5", ws)
	if err != nil {
		return "", nil, err
	}
	alarms, err := a.DB.All("SELECT * FROM alarms WHERE workspace_id=? AND ended_at=0 ORDER BY id DESC LIMIT 6", ws)
	if err != nil {
		return "", nil, err
	}
	last, err := a.DB.All("SELECT r.*,s.name AS stand FROM rides r LEFT JOIN stands s ON s.id=r.stand_id WHERE r.workspace_id=? AND r.kind='session' AND r.ended_at>0 ORDER BY r.ended_at DESC,r.id DESC LIMIT 7", ws)
	if err != nil {
		return "", nil, err
	}
	first := monthStart(now)
	mins := a.DB.Int("SELECT COALESCE(SUM(minutes),0) FROM rides WHERE workspace_id=? AND created_at>=?", ws, first)
	p := s.prefs(a.DB, ws)
	days := []platform.Point{}
	for i := 13; i >= 0; i-- {
		d := time.Unix(now, 0).UTC().Truncate(24*time.Hour).AddDate(0, 0, -i)
		days = append(days, platform.Point{Label: d.Format("2 Jan"), N: a.DB.Int("SELECT COALESCE(SUM(minutes),0) FROM rides WHERE workspace_id=? AND started_at>=? AND started_at<?", ws, d.Unix(), d.Unix()+86400)})
	}
	return "today", Row{"Title": "Overview", "Stands": stands, "Queue": queue, "Queued": a.DB.Int("SELECT COUNT(*) FROM rides WHERE workspace_id=? AND status='queued'", ws), "Asks": asks, "Alarms": alarms, "Last": last, "Minutes": mins, "Cost": cost(mins, p.I("price")), "Priced": p.I("price") > 0, "Limit": a.PlanOf(c.WS).Limits["minutes"], "Days": days, "Names": s.names(ws)}, nil
}
