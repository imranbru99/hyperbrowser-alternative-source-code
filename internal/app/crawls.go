package app

import (
	"archive/zip"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// crawling is the wish to read a site page by page.
type crawling struct {
	URL     string `json:"url"`
	Basis   string `json:"basis"`
	Purpose string `json:"purpose"`
	Most    int64  `json:"most"`
	Depth   *int64 `json:"depth"`
	Pace    int64  `json:"pace"`
	Below   string `json:"below"`
	Skip    list   `json:"skip"`
	Start   bool   `json:"start"`
}

// bases are the reasons why somebody may read a site page by page.
var bases = map[string]string{"own": "It is our own site", "permission": "The owner has allowed it", "public": "Public pages, read politely"}

func (s *service) crawl(db store, ws, user, key int64, w crawling) (int64, error) {
	u, err := guard.Address(w.URL)
	if err != nil {
		return 0, userErr(err.Error())
	}
	u.Fragment = ""
	if bases[w.Basis] == "" {
		return 0, userErr("Say why you may read this site: “basis” is own, permission or public.")
	}
	if w.Purpose = clean(w.Purpose, 80); w.Purpose == "" {
		return 0, userErr("Say what the pages are for: “purpose” is missing.")
	}
	most, pace := int64(2000), int64(1)
	if w.Basis == "public" {
		most, pace = 100, 5
	}
	if w.Most == 0 {
		w.Most = 50
	}
	if w.Most < 1 || w.Most > most {
		return 0, userErr(fmt.Sprintf("With this basis, a crawl reads up to %s pages.", platform.Big(most)))
	}
	if w.Pace == 0 {
		w.Pace = max(3, pace)
	}
	if w.Pace < pace || w.Pace > 600 {
		return 0, userErr(fmt.Sprintf("With this basis, the pause between two pages is between %d and 600 seconds.", pace))
	}
	depth := int64(3)
	if w.Depth != nil {
		depth = *w.Depth
	}
	if depth < 0 || depth > 10 {
		return 0, userErr("The depth is between 0 and 10 links from the first page.")
	}
	if w.Below != "" && (!strings.HasPrefix(w.Below, "/") || len(w.Below) > 200) {
		return 0, userErr("“below” is the beginning of a path, such as /help/.")
	}
	if len(w.Skip) > 20 {
		return 0, userErr("At most 20 parts of addresses can be left out.")
	}
	for _, x := range w.Skip {
		if len(x) > 100 || x == "" {
			return 0, userErr("What is left out are parts of addresses with up to 100 characters.")
		}
	}
	if db.Int("SELECT COUNT(*) FROM crawls WHERE workspace_id=? AND ended_at=0", ws) >= 10 {
		return 0, userErr("Ten crawls are open already.")
	}
	id, err := db.Insert("crawls", Row{"workspace_id": ws, "user_id": user, "key_id": key, "url": u.String(), "basis": w.Basis, "purpose": w.Purpose, "most": w.Most, "depth": depth, "pace": w.Pace, "below": w.Below, "skip": strings.Join(w.Skip, "\n"), "auto": w.Start, "created_at": s.now()})
	if err != nil {
		return 0, err
	}
	z := int64(0)
	call, _, err := s.ask(db, ws, user, key, fetching{URL: u.String(), Purpose: w.Purpose, MaxAge: &z, crawl: id, sitemap: true})
	if err != nil {
		return 0, err
	}
	_, err = db.Run("UPDATE crawls SET call_id=? WHERE id=?", call, id)
	return id, err
}

// belongs reports whether an address is part of a crawl, and returns it without its mark behind #.
func belongs(c Row, address string) (string, bool) {
	u, err := guard.Address(address)
	if err != nil || len(address) > 2000 {
		return "", false
	}
	home, err := url.Parse(c.S("url"))
	if err != nil || !strings.EqualFold(u.Host, home.Host) || u.Scheme != home.Scheme {
		return "", false
	}
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	at := u.String()
	if b := c.S("below"); b != "" && !strings.HasPrefix(u.EscapedPath(), b) {
		return "", false
	}
	for _, x := range strings.Split(c.S("skip"), "\n") {
		if x != "" && strings.Contains(at, x) {
			return "", false
		}
	}
	if i := strings.LastIndexByte(u.Path, '.'); i > strings.LastIndexByte(u.Path, '/') { // files are not pages
		switch strings.ToLower(u.Path[i+1:]) {
		case "jpg", "jpeg", "png", "gif", "webp", "svg", "ico", "pdf", "zip", "gz", "mp3", "mp4", "webm", "css", "js", "woff", "woff2", "xlsx", "docx", "dmg", "exe", "apk":
			return "", false
		}
	}
	return at, true
}

func (s *service) addPages(db store, c Row, urls []string, depth int64) error {
	left := c.I("most") - db.Int("SELECT COUNT(*) FROM crawl_pages WHERE crawl_id=?", c.I("id"))
	for _, x := range urls {
		if left <= 0 {
			break
		}
		at, ok := belongs(c, x)
		if !ok {
			continue
		}
		n, err := db.Changed("INSERT OR IGNORE INTO crawl_pages(crawl_id,url,depth) VALUES(?,?,?)", c.I("id"), at, depth)
		if err != nil {
			return err
		}
		left -= n
	}
	return nil
}

// crawled goes on after a page of a crawl has been read.
func (s *service) crawled(call Row, x wire.ResultMsg) error {
	now := s.now()
	err := s.tx(func(db store, _ func(func())) error {
		c, err := db.One("SELECT * FROM crawls WHERE id=?", call.I("crawl_id"))
		if err != nil || c == nil {
			return err
		}
		id := c.I("id")
		if c.S("status") == "planning" && c.I("call_id") == call.I("id") {
			if x.Verdict != "done" {
				_, err := db.Run("UPDATE crawls SET status='failed',why=?,ended_at=? WHERE id=?", clean(x.Why, 300), now, id)
				return err
			}
			start := c.S("url")
			if u, err := url.Parse(start); err == nil && u.Path == "" {
				u.Path = "/"
				start = u.String()
			}
			if _, err := db.Changed("INSERT OR IGNORE INTO crawl_pages(crawl_id,url,depth) VALUES(?,?,0)", id, start); err != nil {
				return err
			}
			if c.I("depth") > 0 {
				if err := s.addPages(db, c, x.Pages, 1); err != nil {
					return err
				}
			}
			st := "planned"
			if c.B("auto") {
				st = "running"
			}
			_, err := db.Run("UPDATE crawls SET status=?,delay=?,why='' WHERE id=?", st, min(max(x.Delay, 0), 300), id)
			return err
		}
		p, err := db.One("SELECT * FROM crawl_pages WHERE crawl_id=? AND call_id=? AND status='reading'", id, call.I("id"))
		if err != nil || p == nil {
			return err
		}
		next := now + max(c.I("pace"), c.I("delay"))
		if x.Status == 429 || x.Status == 503 {
			st := "waiting"
			if p.I("tries") >= 2 {
				st = "failed"
				if c.S("status") == "running" {
					if _, err := db.Run("UPDATE crawls SET status='stopped',ended_at=? WHERE id=?", now, id); err != nil {
						return err
					}
				}
			}
			if _, err := db.Run("UPDATE crawl_pages SET status=?,tries=tries+1,code=?,why='The site asked for a pause.' WHERE id=?", st, x.Status, p.I("id")); err != nil {
				return err
			}
			_, err := db.Run("UPDATE crawls SET busy=0,next_at=?,why=? WHERE id=?", now+600, fmt.Sprintf("The site answered with %d, so the crawl rests for ten minutes.", x.Status), id)
			return err
		}
		st := x.Verdict
		if st == "done" && x.Status >= 400 {
			st, x.Why = "failed", fmt.Sprintf("The site answered with %d.", x.Status)
		}
		if _, err := db.Run("UPDATE crawl_pages SET status=?,why=?,code=?,title=? WHERE id=?", st, clean(x.Why, 300), x.Status, clean(x.Title, 200), p.I("id")); err != nil {
			return err
		}
		if _, err := db.Run("UPDATE crawls SET busy=0,next_at=?,why='' WHERE id=?", next, id); err != nil {
			return err
		}
		stop := ""
		if p.I("depth") == 0 && x.URL != "" && st == "done" && hostOf(x.URL) != hostOf(c.S("url")) {
			stop = "The first page leads to another site, " + clean(hostOf(x.URL), 100) + ". Crawl that address instead."
		}
		if st == "person" && db.Int("SELECT COUNT(*) FROM crawl_pages WHERE crawl_id=? AND status='person'", id) >= 3 {
			stop = "Three pages asked for a person. The site does not want to be read by a program."
		}
		if stop != "" {
			_, err := db.Run("UPDATE crawls SET status='stopped',why=?,ended_at=? WHERE id=? AND ended_at=0", stop, now, id)
			return err
		}
		if st == "done" && p.I("depth") < c.I("depth") {
			urls := []string{}
			for _, l := range x.Links {
				urls = append(urls, l.URL)
			}
			return s.addPages(db, c, urls, p.I("depth")+1)
		}
		return nil
	})
	s.a.Hub.Publish("crawl:"+call.S("crawl_id"), "state", Row{})
	return err
}

// moveCrawls takes the next page of every running crawl, one at a time.
func (s *service) moveCrawls() {
	now := s.now()
	rs, err := s.a.DB.All("SELECT c.* FROM crawls c JOIN workspaces w ON w.id=c.workspace_id AND w.status='active' WHERE c.status='running' AND c.busy=0 AND (c.next_at<=? OR c.next_at>?+3600)", now, now)
	for _, c := range rs {
		err = s.tx(func(db store, _ func(func())) error {
			p, err := db.One("SELECT * FROM crawl_pages WHERE crawl_id=? AND status='waiting' ORDER BY depth,id LIMIT 1", c.I("id"))
			if err != nil {
				return err
			}
			if p == nil {
				_, err := db.Run("UPDATE crawls SET status='done',ended_at=? WHERE id=?", now, c.I("id"))
				return err
			}
			z := int64(0)
			call, _, err := s.ask(db, c.I("workspace_id"), c.I("user_id"), c.I("key_id"), fetching{URL: p.S("url"), Purpose: c.S("purpose"), Want: list{"markdown", "links"}, MaxAge: &z, crawl: c.I("id")})
			if asUser(err) {
				_, err = db.Run("UPDATE crawls SET status='stopped',why=?,ended_at=? WHERE id=?", err.Error(), now, c.I("id"))
				return err
			}
			if err != nil {
				return err
			}
			if _, err := db.Run("UPDATE crawl_pages SET status='reading',call_id=? WHERE id=?", call, p.I("id")); err != nil {
				return err
			}
			_, err = db.Run("UPDATE crawls SET busy=1 WHERE id=?", c.I("id"))
			return err
		})
		if err != nil {
			break
		}
		s.a.Hub.Publish("crawl:"+c.S("id"), "state", Row{})
	}
	if err != nil {
		slog.Error("crawls", "err", err)
	}
}

func (s *service) crawlOf(ws, id int64) (Row, error) {
	return got(s.a.DB.One("SELECT * FROM crawls WHERE id=? AND workspace_id=?", id, ws))
}

func (s *service) crawlRoutes() {
	a := s.a
	const pages = "SELECT p.*,(SELECT 1 FROM calls k WHERE k.id=p.call_id) AS kept FROM crawl_pages p WHERE p.crawl_id=? ORDER BY p.depth,p.id"
	a.Member("GET /app/crawls", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT c.*,(SELECT COUNT(*) FROM crawl_pages p WHERE p.crawl_id=c.id) AS pages,(SELECT COUNT(*) FROM crawl_pages p WHERE p.crawl_id=c.id AND p.status='done') AS had FROM crawls c WHERE workspace_id=? ORDER BY id DESC LIMIT 100", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("crawls", Row{"Title": "Crawls", "Rows": rs, "Bases": bases})
	})
	a.Member("POST /app/crawls", "editor", func(c *ctx) error {
		num := func(k string) int64 { return Row{"n": c.F(k)}.I("n") }
		d := num("depth")
		var id int64
		if err := s.tx(func(db store, _ func(func())) (err error) {
			id, err = s.crawl(db, c.WSID(), c.UID(), 0, crawling{URL: c.F("url"), Basis: c.F("basis"), Purpose: c.F("purpose"), Most: num("most"), Depth: &d, Pace: num("pace"), Below: c.F("below"), Skip: strings.Fields(c.F("skip"))})
			return err
		}); err != nil {
			return err
		}
		c.Audit("crawl.plan", hostOf(c.F("url")))
		s.wake()
		return c.Go(fmt.Sprintf("/app/crawls/%d", id), "")
	})
	a.Member("GET /app/crawls/{id}", "viewer", func(c *ctx) error {
		r, err := s.crawlOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ps, err := a.DB.All(pages, r.I("id"))
		if err != nil {
			return err
		}
		n := map[string]int64{}
		for _, p := range ps {
			n[p.S("status")]++
		}
		left := (n["waiting"] + n["reading"]) * max(r.I("pace"), r.I("delay"), defaultPace)
		return c.Render("crawl", Row{"Title": "Crawl " + r.S("id"), "R": r, "Pages": ps, "Count": n, "All": int64(len(ps)), "Basis": bases[r.S("basis")], "Left": (left + 59) / 60, "Skip": strings.Fields(r.S("skip")), "Names": s.names(c.WSID()), "Pace": max(r.I("pace"), r.I("delay"))})
	})
	a.Member("GET /app/crawls/{id}/live", "viewer", func(c *ctx) error {
		r, err := s.crawlOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		a.Hub.Stream(c.W, c.R, "crawl:"+r.S("id"))
		return nil
	})
	do := func(c *ctx) (Row, error) {
		r, err := s.crawlOf(c.WSID(), c.ID("id"))
		if err != nil {
			return nil, err
		}
		n := int64(0)
		switch c.R.PathValue("do") {
		case "start":
			n, err = a.DB.Changed("UPDATE crawls SET status='running',next_at=0 WHERE id=? AND status IN ('planned','paused')", r.I("id"))
		case "pause":
			n, err = a.DB.Changed("UPDATE crawls SET status='paused' WHERE id=? AND status='running'", r.I("id"))
		case "stop":
			n, err = a.DB.Changed("UPDATE crawls SET status='stopped',ended_at=? WHERE id=? AND ended_at=0", s.now(), r.I("id"))
			if err == nil {
				_, err = a.DB.Run("UPDATE crawl_pages SET status='waiting' WHERE crawl_id=? AND status='reading'", r.I("id"))
			}
		default:
			return nil, platform.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, userErr("The crawl is " + r.S("status") + ", so this does not fit any more.")
		}
		c.Audit("crawl."+c.R.PathValue("do"), "#"+r.S("id"))
		a.Hub.Publish("crawl:"+r.S("id"), "state", Row{})
		return s.crawlOf(c.WSID(), r.I("id"))
	}
	a.Member("POST /app/crawls/{id}/{do}", "editor", func(c *ctx) error {
		r, err := do(c)
		if err != nil {
			return err
		}
		return c.Go("/app/crawls/"+r.S("id"), "")
	})
	export := func(c *ctx) error {
		r, err := s.crawlOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ps, err := a.DB.All("SELECT p.*,COALESCE(k.result,'{}') AS result FROM crawl_pages p LEFT JOIN calls k ON k.id=p.call_id WHERE p.crawl_id=? ORDER BY p.depth,p.id", r.I("id"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "application/zip")
		c.W.Header().Set("Content-Disposition", `attachment; filename="crawl-`+r.S("id")+`.zip"`)
		z := zip.NewWriter(c.W)
		at := time.Unix(r.I("created_at"), 0).UTC()
		rows := [][]string{}
		for i, p := range ps {
			name := ""
			if x := unjs[wire.ResultMsg](p.S("result")); p.S("status") == "done" && x.MD != "" {
				name = fmt.Sprintf("pages/%04d.md", i+1)
				w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
				if err != nil {
					return err
				}
				if _, err := io.WriteString(w, x.MD+"\n"); err != nil {
					return nil //nolint:nilerr // the reader has gone
				}
			}
			rows = append(rows, []string{p.S("url"), p.S("status"), p.S("code"), p.S("depth"), p.S("title"), p.S("why"), name})
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: "pages.csv", Method: zip.Deflate, Modified: at})
		if err != nil {
			return err
		}
		if table(w, []string{"address", "status", "code", "depth", "title", "why", "file"}, rows) != nil {
			return nil
		}
		return z.Close()
	}
	a.Member("GET /app/crawls/{id}/pages.zip", "viewer", export)
	a.API("GET /api/v1/crawls/{id}/pages.zip", "viewer", export)
	pub := func(r Row) Row {
		out := Row{}
		for _, k := range []string{"id", "url", "basis", "purpose", "most", "depth", "pace", "below", "status", "why", "created_at", "ended_at"} {
			out[k] = r[k]
		}
		out["skip"], out["robots_pause"] = strings.Fields(r.S("skip")), r.I("delay")
		out["pages"] = a.DB.Int("SELECT COUNT(*) FROM crawl_pages WHERE crawl_id=?", r.I("id"))
		out["read"] = a.DB.Int("SELECT COUNT(*) FROM crawl_pages WHERE crawl_id=? AND status='done'", r.I("id"))
		return out
	}
	a.API("POST /api/v1/crawls", "editor", func(c *ctx) error {
		var w crawling
		if err := body(c, &w); err != nil {
			return err
		}
		var id int64
		if err := s.tx(func(db store, _ func(func())) (err error) {
			id, err = s.crawl(db, c.WSID(), c.UID(), s.keyOf(c), w)
			return err
		}); err != nil {
			return err
		}
		s.wake()
		r, err := s.crawlOf(c.WSID(), id)
		if err != nil {
			return err
		}
		return c.JSON(201, pub(r))
	})
	a.API("GET /api/v1/crawls", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT * FROM crawls WHERE workspace_id=? ORDER BY id DESC LIMIT 100", c.WSID())
		if err != nil {
			return err
		}
		for i := range rs {
			rs[i] = pub(rs[i])
		}
		return c.JSON(200, Row{"data": rs})
	})
	a.API("GET /api/v1/crawls/{id}", "viewer", func(c *ctx) error {
		r, err := s.crawlOf(c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ps, err := a.DB.All("SELECT url,depth,status,why,call_id AS page,code,title FROM crawl_pages WHERE crawl_id=? ORDER BY depth,id", r.I("id"))
		if err != nil {
			return err
		}
		out := pub(r)
		out["plan"] = ps
		return c.JSON(200, out)
	})
	a.API("POST /api/v1/crawls/{id}/{do}", "editor", func(c *ctx) error {
		r, err := do(c)
		if err != nil {
			return err
		}
		return c.JSON(200, pub(r))
	})
}
