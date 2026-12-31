// Package app contains the product: machines with browsers, sessions, pages, crawls, watches and profiles.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/agent"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/mask"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

func userErr(s string) error { return platform.UserError(s) }

func asUser(err error) bool { var u platform.UserError; return errors.As(err, &u) }

const schema = `
CREATE TABLE IF NOT EXISTS stands(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'active', capacity INTEGER NOT NULL DEFAULT 0, chrome TEXT NOT NULL DEFAULT '', system TEXT NOT NULL DEFAULT '', private TEXT NOT NULL DEFAULT '', seen_at INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_stands ON stands(workspace_id);
CREATE TABLE IF NOT EXISTS profiles(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, name TEXT NOT NULL, purpose TEXT NOT NULL, sites TEXT NOT NULL, shared INTEGER NOT NULL DEFAULT 0, jar TEXT NOT NULL DEFAULT '', cookies INTEGER NOT NULL DEFAULT 0, lent INTEGER NOT NULL DEFAULT 0, ends_at INTEGER NOT NULL, used_at INTEGER NOT NULL DEFAULT 0, saved_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(workspace_id,name));
CREATE TABLE IF NOT EXISTS rides(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, kind TEXT NOT NULL DEFAULT 'session', purpose TEXT NOT NULL, key_id INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, stand_id INTEGER NOT NULL DEFAULT 0, profile_id INTEGER NOT NULL DEFAULT 0, call_id INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'queued', why TEXT NOT NULL DEFAULT '', ticket TEXT NOT NULL DEFAULT '', spec TEXT NOT NULL DEFAULT '{}', seconds_max INTEGER NOT NULL, record INTEGER NOT NULL DEFAULT 1, stay INTEGER NOT NULL DEFAULT 0, save INTEGER NOT NULL DEFAULT 0,
 held_by INTEGER NOT NULL DEFAULT 0, held_at INTEGER NOT NULL DEFAULT 0, person_seconds INTEGER NOT NULL DEFAULT 0, minutes INTEGER NOT NULL DEFAULT 0, seconds INTEGER NOT NULL DEFAULT 0, requests INTEGER NOT NULL DEFAULT 0, blocked INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, memory INTEGER NOT NULL DEFAULT 0, frames INTEGER NOT NULL DEFAULT 0, trimmed INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_rides ON rides(workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_rides_open ON rides(status) WHERE ended_at=0;
CREATE UNIQUE INDEX IF NOT EXISTS ux_rides_ticket ON rides(ticket) WHERE ticket<>'';
CREATE TABLE IF NOT EXISTS lines(id INTEGER PRIMARY KEY AUTOINCREMENT, ride_id INTEGER NOT NULL REFERENCES rides(id) ON DELETE CASCADE, at INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS ix_lines ON lines(ride_id,id);
CREATE TABLE IF NOT EXISTS frames(ride_id INTEGER NOT NULL REFERENCES rides(id) ON DELETE CASCADE, n INTEGER NOT NULL, at INTEGER NOT NULL, url TEXT NOT NULL, title TEXT NOT NULL, size INTEGER NOT NULL, PRIMARY KEY(ride_id,n));
CREATE TABLE IF NOT EXISTS files(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, ride_id INTEGER NOT NULL REFERENCES rides(id) ON DELETE CASCADE, name TEXT NOT NULL, size INTEGER NOT NULL, way TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_files ON files(ride_id);
CREATE TABLE IF NOT EXISTS asks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, ride_id INTEGER NOT NULL REFERENCES rides(id) ON DELETE CASCADE, kind TEXT NOT NULL, question TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', answer TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, answered_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_asks ON asks(workspace_id,status);
CREATE TABLE IF NOT EXISTS calls(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, ride_id INTEGER NOT NULL DEFAULT 0, crawl_id INTEGER NOT NULL DEFAULT 0, watch_id INTEGER NOT NULL DEFAULT 0, key_id INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, url TEXT NOT NULL, spec TEXT NOT NULL, cache TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued', verdict TEXT NOT NULL DEFAULT '', why TEXT NOT NULL DEFAULT '', final TEXT NOT NULL DEFAULT '', code INTEGER NOT NULL DEFAULT 0, title TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '{}', filled TEXT NOT NULL DEFAULT '', picture INTEGER NOT NULL DEFAULT 0, pdf INTEGER NOT NULL DEFAULT 0, tokens INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_calls ON calls(workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_calls_cache ON calls(workspace_id,cache,id);
CREATE TABLE IF NOT EXISTS crawls(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, key_id INTEGER NOT NULL DEFAULT 0, url TEXT NOT NULL, basis TEXT NOT NULL, purpose TEXT NOT NULL, most INTEGER NOT NULL, depth INTEGER NOT NULL, pace INTEGER NOT NULL, below TEXT NOT NULL DEFAULT '', skip TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'planning', why TEXT NOT NULL DEFAULT '', auto INTEGER NOT NULL DEFAULT 0, call_id INTEGER NOT NULL DEFAULT 0, delay INTEGER NOT NULL DEFAULT 0, busy INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_crawls ON crawls(workspace_id,id);
CREATE TABLE IF NOT EXISTS crawl_pages(id INTEGER PRIMARY KEY AUTOINCREMENT, crawl_id INTEGER NOT NULL REFERENCES crawls(id) ON DELETE CASCADE, url TEXT NOT NULL, depth INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'waiting', why TEXT NOT NULL DEFAULT '', call_id INTEGER NOT NULL DEFAULT 0, tries INTEGER NOT NULL DEFAULT 0, code INTEGER NOT NULL DEFAULT 0, title TEXT NOT NULL DEFAULT '', UNIQUE(crawl_id,url));
CREATE TABLE IF NOT EXISTS watches(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, name TEXT NOT NULL, url TEXT NOT NULL, selector TEXT NOT NULL DEFAULT '', every INTEGER NOT NULL, rule TEXT NOT NULL DEFAULT 'change', word TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', state TEXT NOT NULL DEFAULT '', why TEXT NOT NULL DEFAULT '', call_id INTEGER NOT NULL DEFAULT 0, busy INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_watches ON watches(workspace_id,id);
CREATE TABLE IF NOT EXISTS snaps(id INTEGER PRIMARY KEY AUTOINCREMENT, watch_id INTEGER NOT NULL REFERENCES watches(id) ON DELETE CASCADE, at INTEGER NOT NULL, last_at INTEGER NOT NULL, title TEXT NOT NULL, text TEXT NOT NULL, hash TEXT NOT NULL, added INTEGER NOT NULL DEFAULT 0, gone INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_snaps ON snaps(watch_id,id);
CREATE TABLE IF NOT EXISTS keylimits(key_id INTEGER PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE, workspace_id INTEGER NOT NULL, parallel INTEGER NOT NULL DEFAULT 0, minutes INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS prefs(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, price INTEGER NOT NULL DEFAULT 0, budget INTEGER NOT NULL DEFAULT 0, keep_days INTEGER NOT NULL DEFAULT 30, queue_minutes INTEGER NOT NULL DEFAULT 5, strict INTEGER NOT NULL DEFAULT 0, mail INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS alarms(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, kind TEXT NOT NULL, name TEXT NOT NULL, text TEXT NOT NULL, href TEXT NOT NULL, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX IF NOT EXISTS ux_alarms ON alarms(workspace_id,kind,name) WHERE ended_at=0;
CREATE TABLE IF NOT EXISTS shut(site TEXT PRIMARY KEY, why TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS paces(host TEXT PRIMARY KEY, next_at INTEGER NOT NULL);
`

type service struct {
	a    *platform.App
	bg   context.Context
	now  func() int64
	dir  string
	pump chan struct{} // asks the dispatcher to look at the queue

	turn  sync.Mutex // one dispatcher at a time
	mu    sync.Mutex
	lines map[int64]*line     // stands with a connection
	away  map[int64]time.Time // when a stand was last heard, by the steady clock
	live  map[int64]*live     // sessions that run
	done  map[int64][]chan struct{}
	conns int64
}

func newService(bg context.Context, a *platform.App) *service {
	return &service{a: a, bg: bg, now: platform.Now, dir: a.Cfg.DataDir + "/kept", pump: make(chan struct{}, 1), lines: map[int64]*line{}, away: map[int64]time.Time{}, live: map[int64]*live{}, done: map[int64][]chan struct{}{}}
}

// reader is a database or a transaction.
type reader interface {
	All(q string, args ...any) ([]Row, error)
	One(q string, args ...any) (Row, error)
	Int(q string, args ...any) int64
}

// store offers the helpers of the database inside a transaction.
type store struct{ tx *sql.Tx }

func (s store) All(q string, args ...any) ([]Row, error) {
	rows, err := s.tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := Row{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				r[c] = string(b)
			} else {
				r[c] = vals[i]
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s store) One(q string, args ...any) (Row, error) {
	rs, err := s.All(q, args...)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

func (s store) Int(q string, args ...any) int64 {
	var n sql.NullInt64
	if s.tx.QueryRow(q, args...).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

func (s store) Run(q string, args ...any) (int64, error) { return s.Changed(q, args...) }

func (s store) Changed(q string, args ...any) (int64, error) {
	r, err := s.tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (s store) Insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := s.tx.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// tx runs fn in one transaction. Functions given to later run after it has been stored.
func (s *service) tx(fn func(db store, later func(func())) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	after := []func(){}
	if err := fn(store{t}, func(f func()) { after = append(after, f) }); err != nil {
		return err
	}
	if err := t.Commit(); err != nil {
		return err
	}
	for _, f := range after {
		f()
	}
	return nil
}

// got turns a missing record into the 404 page.
func got(r Row, err error) (Row, error) {
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func unjs[T any](s string) T { var v T; _ = json.Unmarshal([]byte(s), &v); return v }

func clean(s string, n int) string { return mask.Clean(s, n) }

func (s *service) prefs(db reader, ws int64) Row {
	r, _ := db.One("SELECT * FROM prefs WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"price": int64(0), "budget": int64(0), "keep_days": int64(30), "queue_minutes": int64(5), "strict": int64(0), "mail": int64(0)}
	}
	return r
}

// names are the people of a workspace.
func (s *service) names(ws int64) map[int64]string {
	rs, _ := s.a.DB.All("SELECT u.id,u.name FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=?", ws)
	m := map[int64]string{}
	for _, r := range rs {
		m[r.I("id")] = r.S("name")
	}
	return m
}

const mostTokens = 1500

// model is the connection a workspace uses, its own or the shared one.
func (s *service) model(ws int64) agent.Model {
	t := 0.0
	w, _ := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if w.S("llm_base") != "" && w.S("llm_model") != "" {
		return agent.Model{Base: w.S("llm_base"), Name: w.S("llm_model"), Key: s.a.Open(w.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet, Temperature: &t, MaxTokens: mostTokens}
	}
	return agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true, Temperature: &t, MaxTokens: mostTokens}
}

// Setup adds the product to the platform.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(bg, a)
	if err := s.prepare(); err != nil {
		return err
	}
	go s.dispatcher()
	a.Every(bg, time.Second, func(context.Context) { s.tick() })
	a.Every(bg, 20*time.Second, func(context.Context) { s.look() })
	a.Every(bg, time.Hour, func(context.Context) { s.forget() })
	return nil
}

func (s *service) prepare() error {
	if _, err := s.a.DB.Exec(schema); err != nil {
		return err
	}
	if err := s.modules(); err != nil {
		return err
	}
	s.lineRoutes()
	s.standRoutes()
	s.rideRoutes()
	s.liveRoutes()
	s.connectRoutes()
	s.callRoutes()
	s.crawlRoutes()
	s.watchRoutes()
	s.profileRoutes()
	s.numberRoutes()
	s.publicRoutes()
	s.a.Dashboard = s.today
	s.a.Starter = s.starter
	return s.recover()
}

// recover looks at what a stopped server left behind. Stands get time to come back with their open browsers.
func (s *service) recover() error {
	rs, err := s.a.DB.All("SELECT id FROM stands WHERE status='active'")
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, r := range rs {
		s.away[r.I("id")] = time.Now()
	}
	s.mu.Unlock()
	open, err := s.a.DB.All("SELECT * FROM rides WHERE status IN ('starting','running')")
	if err != nil {
		return err
	}
	for _, r := range open {
		s.track(r)
	}
	for _, q := range []string{
		"UPDATE rides SET held_by=0,held_at=0 WHERE held_by>0",
		// a server that was killed between two steps leaves these behind
		"UPDATE calls SET status='done',ended_at=created_at,verdict='failed',why='The server was stopped in the middle.' WHERE status='queued' AND NOT EXISTS(SELECT 1 FROM rides r WHERE r.id=calls.ride_id AND r.ended_at=0)",
		"UPDATE crawl_pages SET status='waiting' WHERE status='reading' AND NOT EXISTS(SELECT 1 FROM calls k WHERE k.id=crawl_pages.call_id AND k.status<>'done')",
		"UPDATE crawls SET busy=0 WHERE busy=1 AND NOT EXISTS(SELECT 1 FROM crawl_pages p WHERE p.crawl_id=crawls.id AND p.status='reading')",
		"UPDATE crawls SET status='failed',why='The server was stopped in the middle of the plan.',ended_at=created_at WHERE status='planning' AND NOT EXISTS(SELECT 1 FROM calls k WHERE k.id=crawls.call_id AND k.status<>'done')",
		"UPDATE watches SET busy=0 WHERE busy=1 AND NOT EXISTS(SELECT 1 FROM calls k WHERE k.id=watches.call_id AND k.status<>'done')",
	} {
		if _, err := s.a.DB.Run(q); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) modules() error {
	a := s.a
	if err := a.AddResource(&platform.Resource{Key: "purposes", Title: "Purposes", Singular: "purpose", Icon: "list", Order: "name", Write: "manager",
		Desc: "What browsers are used for here, who answers for it, and the bounds it has. A session that names such a purpose gets its settings and stays inside of them.",
		Fields: []platform.Field{
			{Name: "name", Label: "Purpose", Type: "text", Required: true, List: true, Help: "Programs name it when they ask for a browser"},
			{Name: "answers", Label: "Who answers for it", Type: "text", Required: true, List: true},
			{Name: "minutes", Label: "Longest session in minutes", Type: "number", Default: "10", List: true},
			{Name: "sites", Label: "Allowed sites", Type: "textarea", Help: "One in each line, such as example.com or *.example.com. Empty means every public site."},
			{Name: "downloads", Label: "Downloads may be kept", Type: "bool", List: true},
			{Name: "record", Label: "Always record", Type: "bool", Default: "1", List: true},
			{Name: "note", Label: "Note", Type: "textarea"},
		},
		Check: func(c *ctx, r Row) error {
			r["name"], r["answers"], r["note"] = clean(r.S("name"), 80), clean(r.S("answers"), 80), mask.Block(r.S("note"), 1000)
			if r.S("name") == "" || r.S("answers") == "" {
				return userErr("Write the purpose and who answers for it.")
			}
			if n := r.I("minutes"); n < 1 || n > 1440 {
				return userErr("The longest session is between 1 and 1,440 minutes.")
			}
			ss, err := guard.ParseSites(r.S("sites"))
			if err != nil {
				return userErr(err.Error())
			}
			r["sites"] = guard.Join(ss)
			return nil
		}}); err != nil {
		return err
	}
	return a.AddResource(&platform.Resource{Key: "siterules", Title: "Site rules", Singular: "site rule", Icon: "globe", Order: "site", Write: "manager",
		Desc: "Rules for single sites. “closed” keeps every browser of this workspace away. “slow” sets the pause between two pages that are fetched without a program.",
		Fields: []platform.Field{
			{Name: "site", Label: "Site", Type: "text", Required: true, List: true, Help: "example.com, or *.example.com for everything below it"},
			{Name: "rule", Label: "Rule", Type: "select", Options: []string{"closed", "slow"}, Default: "closed", List: true},
			{Name: "seconds", Label: "Seconds between two pages", Type: "number", Default: "10", List: true, Help: "For “slow”"},
			{Name: "note", Label: "Why", Type: "text", List: true},
		},
		Check: func(_ *ctx, r Row) error {
			x, err := guard.ParseSite(r.S("site"))
			if err != nil {
				return userErr(err.Error())
			}
			r["site"], r["note"] = x.String(), clean(r.S("note"), 200)
			if n := r.I("seconds"); n < 1 || n > 3600 {
				return userErr("The pause is between 1 and 3,600 seconds.")
			}
			return nil
		}})
}

// starter gives a new workspace its first purpose.
func (s *service) starter(ws, owner int64) error {
	_, err := s.a.DB.Insert("purposes", Row{"workspace_id": ws, "created_by": owner, "name": "Trying it out", "answers": "The owner of this workspace", "minutes": 10, "record": 1, "created_at": s.now(), "updated_at": s.now()})
	return err
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return platform.Big(n) + " " + many
}
