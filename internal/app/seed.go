package app

import (
	"embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// The sessions, pages and the crawl in here are real ones: they were recorded on the practice pages of this server.
//
//go:embed demo
var demo embed.FS

type taped struct {
	Rides []struct {
		Spec                                                              string
		Seconds, Requests, Blocked, Bytes, Memory, Frames, Person_seconds int64 //nolint:revive // names of the columns
		Lines, Pictures                                                   []Row
	}
	Calls, Pages []Row
}

// Seed loads the demo.
func Seed(a *platform.App, ws, owner int64) error { return seedAt(a, ws, owner, platform.Now()) }

func seedAt(a *platform.App, ws, owner, now int64) error {
	raw, err := demo.ReadFile("demo/demo.json")
	if err != nil {
		return err
	}
	u, err := url.Parse(a.Cfg.BaseURL)
	if err != nil {
		return err
	}
	var t taped
	if err := json.Unmarshal([]byte(strings.NewReplacer("{{base}}", a.Cfg.BaseURL, "{{host}}", u.Host).Replace(string(raw))), &t); err != nil {
		return err
	}
	s := &service{a: a, dir: a.Cfg.DataDir + "/kept", now: func() int64 { return now }}
	var fail error
	put := func(table string, r Row) int64 {
		if fail != nil {
			return 0
		}
		id, err := a.DB.Insert(table, r)
		fail = err
		return id
	}
	who := map[string]int64{}
	for _, r := range []string{"manager", "editor", "viewer"} {
		who[r] = a.DB.Int("SELECT id FROM users WHERE email=?", r+"@demo.test")
	}
	const hour, day = int64(3600), int64(86400)

	here := put("stands", Row{"workspace_id": ws, "name": "This computer", "hash": platform.Hash(platform.Token(24)), "capacity": 4, "user_id": who["manager"], "created_at": now - 46*day})
	mac := put("stands", Row{"workspace_id": ws, "name": "Studio Mac mini", "hash": platform.Hash(platform.Token(24)), "capacity": 6, "chrome": "158.0.7900.61", "system": "darwin/arm64", "seen_at": now - 50*60, "user_id": who["manager"], "created_at": now - 45*day})
	keys := map[string]int64{}
	for _, k := range []string{"Night checks", "Invoice script", "Manual pictures"} {
		by := who["editor"]
		if k == "Invoice script" {
			by = who["manager"]
		}
		keys[k] = put("api_keys", Row{"workspace_id": ws, "name": k, "hash": platform.Hash(platform.Token(24)), "prefix": "sk_demo", "role": "editor", "created_by": by, "created_at": now - 44*day})
	}
	put("keylimits", Row{"key_id": keys["Manual pictures"], "workspace_id": ws, "parallel": 2, "minutes": 600})
	put("prefs", Row{"workspace_id": ws, "price": 45, "budget": 4000, "keep_days": 30, "queue_minutes": 5, "strict": 0, "mail": 0})
	for _, p := range []Row{
		{"name": "Check the shop every night", "answers": "Elena Editor", "minutes": 10, "sites": u.Host, "downloads": 0, "record": 1, "note": "Opens the shop, looks at every lamp, and tells us what is sold out."},
		{"name": "Fetch the orders", "answers": "Mahin Manager", "minutes": 15, "sites": u.Host, "downloads": 1, "record": 1, "note": "Reads the orders each morning. When the shop has signed us out, somebody has to sign in."},
		{"name": "Pictures for the manual", "answers": "Elena Editor", "minutes": 30, "sites": "", "downloads": 0, "record": 1, "note": "Takes the pictures of the handbook again after every release."},
		{"name": "Trying it out", "answers": "Olivia Owner", "minutes": 10, "sites": "", "downloads": 0, "record": 1, "note": ""},
	} {
		p["workspace_id"], p["created_by"], p["created_at"], p["updated_at"] = ws, owner, now-44*day, now-44*day
		put("purposes", p)
	}
	for _, r := range []Row{{"site": "*.ads.example", "rule": "closed", "seconds": 10, "note": "Slows every page down and is of no use to us"}, {"site": "supplier.example", "rule": "slow", "seconds": 20, "note": "Small server, asked for by phone"}} {
		r["workspace_id"], r["created_by"], r["created_at"], r["updated_at"] = ws, owner, now-40*day, now-40*day
		put("siterules", r)
	}

	// what has run in the last weeks, without recordings
	jobs := []struct {
		name, key string
		mins      int64
		every     int64
		at        int64
	}{
		{"Check the shop every night", "Night checks", 4, 1, 7}, {"Fetch the orders", "Invoice script", 3, 1, 5}, {"Pictures for the manual", "Manual pictures", 12, 4, 9}, {"Pictures for the manual", "Manual pictures", 9, 4, 10}, {"Compare the price lists", "Invoice script", 7, 2, 11},
	}
	var used int64
	for d := int64(43); d >= 1; d-- {
		for i, j := range jobs {
			if (d+int64(i))%j.every != 0 {
				continue
			}
			at := now - d*day - j.at*hour/2 - (d*37+int64(i)*11)%50*60
			mins := j.mins + (d*7+int64(i)*3)%4
			st, why, secs := "done", "Closed by the program.", mins*60-(d*13+int64(i)*17)%55
			switch (d*5 + int64(i)*7) % 31 {
			case 3:
				st, why, secs, mins = "expired", "The time of the session was used up.", 600, 10
			case 11:
				st, why = "failed", "The pages used more than 2000 megabytes of memory."
			case 19:
				st, why = "lost", "The machine was not heard for 45 seconds."
			}
			m := here
			if (d+int64(i))%3 == 0 {
				m = mac
			}
			put("rides", Row{"workspace_id": ws, "purpose": j.name, "key_id": keys[j.key], "user_id": a.DB.Int("SELECT created_by FROM api_keys WHERE id=?", keys[j.key]), "stand_id": m, "status": st, "why": why, "spec": js(wire.StartMsg{Seconds: 600, Width: 1280, Height: 800, Record: true}), "seconds_max": 600, "trimmed": 1, "minutes": mins, "seconds": secs, "requests": 60 + (d*31+int64(i)*17)%180, "blocked": (d + int64(i)) % 4, "bytes": 2_000_000 + d*31337, "memory": 340 + (d*29+int64(i)*41)%300, "created_at": at, "started_at": at + (d+int64(i))%5, "ended_at": at + (d+int64(i))%5 + secs})
			if at >= monthStart(now) {
				used += mins
			}
		}
	}

	// three sessions that can be replayed
	for i, x := range t.Rides {
		j := []struct {
			name, key, by, why string
			ago                int64
		}{{"Check the shop every night", "Night checks", "editor", "", 9 * hour}, {"Fetch the orders", "Invoice script", "manager", "", 3 * hour}, {"Pictures for the manual", "Manual pictures", "editor", "", 100 * 60}}[i]
		at := now - j.ago
		id := put("rides", Row{"workspace_id": ws, "purpose": j.name, "key_id": keys[j.key], "user_id": who[j.by], "stand_id": here, "status": "done", "why": "Closed by the program.", "spec": x.Spec, "seconds_max": unjs[wire.StartMsg](x.Spec).Seconds, "minutes": 1, "seconds": x.Seconds, "person_seconds": x.Person_seconds, "requests": x.Requests, "blocked": x.Blocked, "bytes": x.Bytes, "memory": x.Memory, "frames": x.Frames, "created_at": at, "started_at": at + 1, "ended_at": at + 1 + x.Seconds})
		if at >= monthStart(now) {
			used++
		}
		for _, l := range x.Lines {
			l["ride_id"] = id
			put("lines", l)
		}
		for _, f := range x.Pictures {
			b, err := demo.ReadFile(fmt.Sprintf("demo/ride%d-%d.jpg", i+1, f.I("n")))
			if err != nil {
				return err
			}
			f["ride_id"] = id
			put("frames", f)
			if fail == nil {
				fail = s.put("ride", id, "p"+f.S("n"), b)
			}
		}
		if i == 1 {
			put("asks", Row{"workspace_id": ws, "ride_id": id, "kind": "sign-in", "question": "The shop has signed us out. Please sign in, then give the page back.", "status": "answered", "answer": "Signed in with the account of the office.", "user_id": who["editor"], "created_at": at + 2, "answered_at": at + 6})
		}
	}

	// single pages and a crawl
	page := func(c Row, crawl, at int64) int64 {
		return put("calls", Row{"workspace_id": ws, "crawl_id": crawl, "user_id": who["editor"], "url": c["url"], "spec": c["spec"], "cache": "", "status": "done", "verdict": c["verdict"], "why": c["why"], "final": c["final"], "code": c["code"], "title": c["title"], "result": c["result"], "picture": c["picture"], "created_at": at, "ended_at": at + 2})
	}
	for i, c := range t.Calls {
		at := now - []int64{26, 5, 4}[i]*hour
		id := page(c, 0, at)
		if c.I("picture") > 0 && fail == nil {
			b, err := demo.ReadFile(fmt.Sprintf("demo/call%d.jpg", i+1))
			if err != nil {
				return err
			}
			fail = s.put("call", id, "picture", b)
		}
		if c.S("verdict") == "person" {
			put("alarms", Row{"workspace_id": ws, "kind": "person", "name": fmt.Sprintf("call %d", id), "text": "A page asks for a person: " + u.Host, "href": fmt.Sprintf("/app/pages/%d", id), "created_at": at + 2})
		}
	}
	at := now - 2*day - 3*hour
	crawl := put("crawls", Row{"workspace_id": ws, "user_id": who["editor"], "url": a.Cfg.BaseURL + "/practice", "basis": "own", "purpose": "Copy of our shop", "most": 20, "depth": 2, "pace": 1, "below": "/practice", "skip": "/orders", "status": "done", "created_at": at, "ended_at": at + 60})
	for i, p := range t.Pages {
		c := Row{"url": p["url"], "spec": p["spec"], "verdict": p["status"], "why": p["why"], "final": p["url"], "code": p["code"], "title": p["title"], "result": p["result"], "picture": 0}
		id := page(c, crawl, at+int64(i)*4)
		put("crawl_pages", Row{"crawl_id": crawl, "url": p["url"], "depth": p["depth"], "status": p["status"], "why": p["why"], "code": p["code"], "title": p["title"], "call_id": id})
	}

	// a watch with the states of the last weeks
	watch := put("watches", Row{"workspace_id": ws, "user_id": who["editor"], "name": "Prices of the lamp shop", "url": a.Cfg.BaseURL + "/practice/lamps", "selector": ".lamps", "every": day, "rule": "change", "status": "active", "state": "ok", "next_at": now + 5*hour, "created_at": now - 22*day})
	old := ""
	for _, back := range []int64{21, 14, 7, 0} {
		at := now - back*day - 3*hour
		text := shopText(shop(at))
		if text == old {
			continue
		}
		var add, gone int64
		if old != "" {
			_, add, gone = compare(old, text)
		}
		until := at
		if back > 0 {
			until = at + 6*day
		}
		put("snaps", Row{"watch_id": watch, "at": at, "last_at": until, "title": "All lamps", "text": text, "hash": platform.Hash(text), "added": add, "gone": gone})
		old = text
	}
	put("watches", Row{"workspace_id": ws, "user_id": who["manager"], "name": "Is the desk lamp back?", "url": a.Cfg.BaseURL + "/practice/lamps/4", "selector": "table", "every": 6 * hour, "rule": "gone", "word": "Sold out", "status": "paused", "next_at": now, "created_at": now - 3*day})

	// a profile that is signed in at the practice shop, and one that is not
	jar := []wire.Cookie{{Name: "practice", Value: "guest", Domain: u.Hostname(), Path: "/practice", Expires: float64(now + 30*day), HTTPOnly: true, SameSite: "Lax"}}
	put("profiles", Row{"workspace_id": ws, "user_id": who["editor"], "name": "Orders of the lamp shop", "purpose": "The account of the office, for the script that reads the orders", "sites": u.Host, "shared": 1, "jar": a.Seal(js(jar)), "cookies": 1, "ends_at": now + 25*day, "used_at": now - 3*hour, "saved_at": now - 3*hour, "created_at": now - 20*day})
	put("profiles", Row{"workspace_id": ws, "user_id": who["manager"], "name": "Portal of the tax office", "purpose": "Monthly invoices", "sites": "portal.example\n*.portal.example", "ends_at": now + 60*day, "created_at": now - 2*day})
	if fail == nil && used > 0 {
		a.Meter(ws, "minutes", used)
	}
	return fail
}

// shopText is the list of lamps as it is read from the practice page.
func shopText(ls []Lamp) string {
	out := []string{}
	for _, l := range ls {
		left := "Sold out"
		if l.Left > 0 {
			left = fmt.Sprintf("%d left", l.Left)
		}
		out = append(out, l.Name, l.About, l.Price()+" "+left)
	}
	return strings.Join(out, "\n")
}
