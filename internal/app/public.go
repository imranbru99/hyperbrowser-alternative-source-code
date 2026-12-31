package app

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
)

// Lamp is an article of the practice shop.
type Lamp struct {
	N           int
	Name, About string
	Cents       int64
	Left        int
}

// Price is written as a shop would do it.
func (l Lamp) Price() string { return fmt.Sprintf("%d.%02d", l.Cents/100, l.Cents%100) }

var lamps = []Lamp{
	{1, "Harbour lamp", "A round glass in a brass cage, for walls that get wet.", 8900, 14},
	{2, "Reading lamp Nora", "Bends to the page and stays there. Warm light, small foot.", 5450, 3},
	{3, "Lantern No. 7", "Tin and glass, for a candle or a bulb of up to five watts.", 3200, 41},
	{4, "Desk lamp Ibis", "One long neck, one hinge, no screws that loosen.", 11900, 0},
	{5, "Night light Pebble", "Glows like a coal and goes out by itself after two hours.", 1990, 77},
	{6, "Ceiling lamp Drum", "Linen on a steel ring, 50 centimetres wide.", 14900, 6},
	{7, "Clamp lamp Finch", "Holds on to shelves, beds and easels up to four centimetres thick.", 3950, 22},
	{8, "Stair light Row", "Six small lights on one cable, each three steps apart.", 7600, 9},
}

// shop is what the shop offers in one week. Every week two lamps become cheaper, so that a watch has something to see.
func shop(now int64) []Lamp {
	out := append([]Lamp{}, lamps...)
	w := int(now / week)
	for i, k := range []int{w % len(out), (w + 3) % len(out)} {
		out[k].Cents = out[k].Cents * int64(80+5*i) / 100
	}
	return out
}

func (s *service) publicRoutes() {
	a := s.a
	a.Public("GET /robot", func(c *ctx) error {
		return c.Render("robot", Row{"Title": "The browser that visited you", "Base": a.Cfg.BaseURL})
	})
	page := func(path, name string, fn func(*ctx) (Row, error)) {
		a.Public(path, func(c *ctx) error {
			r := Row{}
			if fn != nil {
				var err error
				if r, err = fn(c); err != nil {
					return err
				}
			}
			r["Page"] = name
			if r["Title"] == nil {
				r["Title"] = "Lamp shop for practice"
			}
			return c.Render("practice", r)
		})
	}
	page("GET /practice", "home", nil)
	page("GET /practice/lamps", "lamps", func(*ctx) (Row, error) { return Row{"Title": "All lamps", "Lamps": shop(s.now())}, nil })
	page("GET /practice/lamps/{n}", "lamp", func(c *ctx) (Row, error) {
		for _, l := range shop(s.now()) {
			if int64(l.N) == c.ID("n") {
				return Row{"Title": l.Name, "Lamp": l}, nil
			}
		}
		return nil, platform.ErrNotFound
	})
	page("GET /practice/late", "late", func(*ctx) (Row, error) { return Row{"Title": "A page that takes its time"}, nil })
	page("GET /practice/check", "check", func(*ctx) (Row, error) { return Row{"Title": "Are you a person?"}, nil })
	page("GET /practice/orders", "orders", func(c *ctx) (Row, error) {
		k, err := c.R.Cookie("practice")
		return Row{"Title": "Your orders", "In": err == nil && k.Value == "guest", "Wrong": c.F("wrong") != ""}, nil
	})
	a.Public("POST /practice/orders", func(c *ctx) error {
		if c.F("name") != "guest" || c.F("password") != "lantern" {
			http.Redirect(c.W, c.R, "/practice/orders?wrong=1", http.StatusSeeOther)
			return nil
		}
		http.SetCookie(c.W, &http.Cookie{Name: "practice", Value: "guest", Path: "/practice", MaxAge: int((24 * time.Hour).Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(a.Cfg.BaseURL, "https:")})
		http.Redirect(c.W, c.R, "/practice/orders", http.StatusSeeOther)
		return nil
	})
}
