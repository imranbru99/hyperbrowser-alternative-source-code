package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// profileFor loads a profile that a person may use: an own one, or one whose owner shares it.
func (s *service) profileFor(db reader, ws, user, id int64) (Row, error) {
	p, err := db.One("SELECT * FROM profiles WHERE id=? AND workspace_id=? AND (user_id=? OR shared=1)", id, ws, user)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, userErr("There is no such profile that you may use.")
	}
	if p.I("ends_at") <= s.now() {
		return nil, userErr("The time of the profile “" + p.S("name") + "” is over. Its owner can extend it.")
	}
	return p, nil
}

// usable lists the profiles a person may use now.
func (s *service) usable(ws, user int64) ([]Row, error) {
	return s.a.DB.All("SELECT id,name,sites,lent,cookies FROM profiles WHERE workspace_id=? AND (user_id=? OR shared=1) AND ends_at>? ORDER BY name", ws, user, s.now())
}

// giveBack takes the cookies of an ended session into its profile, if the session was meant to do that, and frees the profile.
func (s *service) giveBack(r Row, e wire.EndedMsg) {
	p := r.I("profile_id")
	if r.B("save") && e.JarOK && len(e.Jar) <= 500 {
		_, _ = s.a.DB.Run("UPDATE profiles SET jar=?,cookies=?,saved_at=? WHERE id=? AND lent=? AND ends_at>?", s.a.Seal(js(e.Jar)), len(e.Jar), s.now(), p, r.I("id"), s.now())
	}
	_, _ = s.a.DB.Run("UPDATE profiles SET lent=0 WHERE id=? AND lent=?", p, r.I("id"))
}

// home is the address at which a site is most likely found.
func home(site string) string {
	if h, _, _ := strings.Cut(site, ":"); h == "localhost" || strings.HasPrefix(h, "127.") {
		return "http://" + site
	}
	return "https://" + site
}

func (s *service) profileRoutes() {
	a := s.a
	const list = "SELECT p.id,p.name,p.purpose,p.sites,p.shared,p.cookies,p.lent,p.ends_at,p.used_at,p.saved_at,p.created_at,p.user_id FROM profiles p WHERE p.workspace_id=?"
	a.Member("GET /app/profiles", "viewer", func(c *ctx) error {
		rs, err := a.DB.All(list+" ORDER BY p.name", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("profiles", Row{"Title": "Profiles", "Rows": rs, "Now": s.now(), "Names": s.names(c.WSID())})
	})
	a.API("GET /api/v1/profiles", "viewer", func(c *ctx) error {
		rs, err := a.DB.All(list+" ORDER BY p.id", c.WSID())
		if err != nil {
			return err
		}
		for _, r := range rs {
			r["sites"], r["shared"], r["lent"] = strings.Fields(r.S("sites")), r.B("shared"), r.I("lent") > 0
		}
		return c.JSON(200, Row{"data": rs})
	})
	read := func(c *ctx) (Row, error) {
		days := Row{"n": c.F("days")}.I("n")
		if days < 1 || days > 365 {
			return nil, userErr("A profile lives between 1 and 365 days.")
		}
		ss, err := guard.ParseSites(c.F("sites"))
		if err != nil {
			return nil, userErr(err.Error())
		}
		if len(ss) == 0 {
			return nil, userErr("Name the sites whose cookies the profile keeps.")
		}
		name, why := clean(c.F("name"), 60), clean(c.F("purpose"), 200)
		if name == "" || why == "" {
			return nil, userErr("Give the profile a name and say what it is for.")
		}
		return Row{"name": name, "purpose": why, "sites": guard.Join(ss), "shared": c.F("shared") == "1", "ends_at": s.now() + days*86400}, nil
	}
	a.Member("GET /app/profiles/add", "editor", func(c *ctx) error {
		return c.Render("profile", Row{"Title": "Add a profile", "P": Row{}, "Days": 30, "Edit": true})
	})
	a.Member("POST /app/profiles", "editor", func(c *ctx) error {
		p, err := read(c)
		if err != nil {
			return err
		}
		var id int64
		if err := s.tx(func(db store, _ func(func())) error {
			if lim, ok := a.PlanOf(c.WS).Limits["profiles"]; ok && lim >= 0 && db.Int("SELECT COUNT(*) FROM profiles WHERE workspace_id=?", c.WSID()) >= lim {
				return userErr(fmt.Sprintf("Your plan includes %s. Upgrade to add more.", plural(lim, "profile", "profiles")))
			}
			if db.Int("SELECT COUNT(*) FROM profiles WHERE workspace_id=? AND name=?", c.WSID(), p.S("name")) > 0 {
				return userErr("There is a profile with this name already.")
			}
			p["workspace_id"], p["user_id"], p["created_at"] = c.WSID(), c.UID(), s.now()
			id, err = db.Insert("profiles", p)
			return err
		}); err != nil {
			return err
		}
		c.Audit("profile.add", p.S("name"))
		return c.Go(fmt.Sprintf("/app/profiles/%d", id), "Added. Sign in once, so that the profile has something to keep.")
	})
	one := func(c *ctx, change bool) (Row, error) {
		p, err := got(a.DB.One("SELECT * FROM profiles WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID()))
		if err != nil {
			return nil, err
		}
		delete(p, "jar")
		if change && p.I("user_id") != c.UID() {
			return nil, userErr("Only its owner can change a profile.")
		}
		return p, nil
	}
	a.Member("GET /app/profiles/{id}", "viewer", func(c *ctx) error {
		p, err := one(c, false)
		if err != nil {
			return err
		}
		rs, err := a.DB.All("SELECT id,purpose,status,user_id,created_at,save FROM rides WHERE workspace_id=? AND profile_id=? ORDER BY id DESC LIMIT 20", c.WSID(), p.I("id"))
		if err != nil {
			return err
		}
		first, _, _ := strings.Cut(p.S("sites"), "\n")
		return c.Render("profile", Row{"Title": p.S("name"), "P": p, "Rides": rs, "Names": s.names(c.WSID()), "Mine": p.I("user_id") == c.UID(), "Days": max(1, (p.I("ends_at")-s.now()+86399)/86400), "Over": p.I("ends_at") <= s.now(), "First": home(strings.TrimPrefix(first, "*.")), "Edit": p.I("user_id") == c.UID() && c.Can("editor"), "Use": c.Can("editor") && (p.I("user_id") == c.UID() || p.B("shared"))})
	})
	a.Member("POST /app/profiles/{id}", "editor", func(c *ctx) error {
		old, err := one(c, true)
		if err != nil {
			return err
		}
		p, err := read(c)
		if err != nil {
			return err
		}
		if err := s.tx(func(db store, _ func(func())) error {
			if db.Int("SELECT COUNT(*) FROM profiles WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), p.S("name"), old.I("id")) > 0 {
				return userErr("There is a profile with this name already.")
			}
			q := "UPDATE profiles SET name=?,purpose=?,sites=?,shared=?,ends_at=? WHERE id=?"
			if p.S("sites") != old.S("sites") { // cookies of other sites do not move along
				q = "UPDATE profiles SET jar='',cookies=0,name=?,purpose=?,sites=?,shared=?,ends_at=? WHERE id=?"
			}
			_, err := db.Run(q, p.S("name"), p.S("purpose"), p.S("sites"), p["shared"], p.I("ends_at"), old.I("id"))
			return err
		}); err != nil {
			return err
		}
		c.Audit("profile.change", p.S("name"))
		msg := "Saved."
		if p.S("sites") != old.S("sites") {
			msg = "Saved. Because the sites changed, the kept cookies were deleted."
		}
		return c.Go("/app/profiles/"+old.S("id"), msg)
	})
	a.Member("POST /app/profiles/{id}/signin", "editor", func(c *ctx) error {
		p, err := one(c, false)
		if err != nil {
			return err
		}
		if p.I("user_id") != c.UID() {
			return userErr("Only its owner signs in for a profile.")
		}
		rec := false
		var id int64
		if err := s.tx(func(db store, _ func(func())) (err error) {
			id, _, err = s.create(db, c.WSID(), c.UID(), 0, want{Purpose: "Sign in for " + p.S("name"), Minutes: 15, Stay: true, Record: &rec, Profile: p.I("id"), Save: true, URL: c.F("url"), signIn: true})
			return err
		}); err != nil {
			return err
		}
		s.wake()
		c.Audit("profile.signin", p.S("name"))
		_, _ = s.waitFor(c.R.Context(), id, 8*time.Second)
		return c.Go(fmt.Sprintf("/app/sessions/%d", id), "Take over, sign in, give the page back and stop the session. Then the profile keeps the sign-in.")
	})
	a.Member("POST /app/profiles/{id}/delete", "editor", func(c *ctx) error {
		p, err := one(c, false)
		if err != nil {
			return err
		}
		if p.I("user_id") != c.UID() && !c.Can("manager") {
			return platform.ErrForbidden
		}
		if p.I("lent") > 0 {
			return userErr("The profile is lent to session " + p.S("lent") + ". Stop it first.")
		}
		if _, err := a.DB.Run("DELETE FROM profiles WHERE id=? AND lent=0", p.I("id")); err != nil {
			return err
		}
		c.Audit("profile.delete", p.S("name"))
		return c.Go("/app/profiles", "Deleted, with everything it kept.")
	})
}
