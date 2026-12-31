package app

import (
	"archive/zip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/mask"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"
	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/wire"
)

// Pictures and files lie beside the database, each encrypted with a key made from the secret of the server.

func (s *service) box() cipher.AEAD {
	k := sha256.Sum256([]byte("kept:" + s.a.Cfg.Secret))
	b, _ := aes.NewCipher(k[:])
	g, _ := cipher.NewGCM(b)
	return g
}

func (s *service) folder(kind string, id int64) string {
	return filepath.Join(s.dir, kind+"-"+strconv.FormatInt(id, 10))
}

// put stores bytes under a name. The name is part of what is sealed, so files cannot be exchanged for each other.
func (s *service) put(kind string, id int64, name string, b []byte) error {
	d := s.folder(kind, id)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	g := s.box()
	n := make([]byte, g.NonceSize())
	_, _ = rand.Read(n)
	p := filepath.Join(d, name)
	if err := os.WriteFile(p+".new", g.Seal(n, n, b, []byte(kind+strconv.FormatInt(id, 10)+name)), 0o600); err != nil {
		return err
	}
	return os.Rename(p+".new", p)
}

func (s *service) take(kind string, id int64, name string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(s.folder(kind, id), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, platform.ErrNotFound
	}
	g := s.box()
	if err != nil || len(b) < g.NonceSize() {
		return nil, errors.New("a kept file cannot be read")
	}
	return g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], []byte(kind+strconv.FormatInt(id, 10)+name))
}

func (s *service) drop(kind string, id int64) {
	if err := os.RemoveAll(s.folder(kind, id)); err != nil {
		slog.Error("deleting kept files", "err", err)
	}
}

const (
	mostLines  = 6000
	mostFrames = 900
	mostStored = 60 << 20 // pictures of one session
	mostKept   = 40       // files of one session, both ways
)

// keepLines writes what a stand reports. It has hidden secrets already; this is done once more, since a stand may be older.
func (s *service) keepLines(r Row, es []wire.Event) error {
	id := r.I("id")
	have := s.a.DB.Int("SELECT COUNT(*) FROM lines WHERE ride_id=?", id)
	out := []Row{}
	err := s.tx(func(db store, _ func(func())) error {
		for _, e := range es {
			if have >= mostLines {
				break
			}
			have++
			x := Row{"ride_id": id, "at": max(0, e.At), "kind": clean(e.Kind, 20), "text": clean(mask.Text(e.Text), 400), "detail": mask.Block(mask.Text(e.Detail), 1500)}
			if _, err := db.Insert("lines", x); err != nil {
				return err
			}
			if len(out) < 100 {
				out = append(out, Row{"at": x["at"], "kind": x["kind"], "text": x["text"], "detail": x["detail"]})
			}
		}
		return nil
	})
	if err == nil && len(out) > 0 {
		s.a.Hub.Publish("ride:"+r.S("id"), "lines", out)
	}
	return err
}

func jpeg(b []byte) bool { return len(b) > 100 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff }

func (s *service) keepFrame(r Row, f wire.FrameMsg) error {
	if !jpeg(f.JPEG) {
		return nil
	}
	id := r.I("id")
	v := s.liveOf(id)
	var holder int64
	if v != nil {
		v.mu.Lock()
		holder = v.holder
		v.mu.Unlock()
	}
	topic := fmt.Sprintf("frame:%d", id)
	if holder > 0 { // only the person who has the page sees it now
		topic = fmt.Sprintf("held:%d:%d", id, holder)
	}
	s.a.Hub.Publish(topic, "frame", Row{"url": mask.URL(f.URL), "title": clean(f.Title, 200), "jpeg": f.JPEG})
	if !f.Keep || holder > 0 || !r.B("record") {
		return nil
	}
	n := r.I("frames")
	if n >= mostFrames || s.a.DB.Int("SELECT COALESCE(SUM(size),0) FROM frames WHERE ride_id=?", id) > mostStored {
		return nil
	}
	if err := s.put("ride", id, "p"+strconv.FormatInt(n+1, 10), f.JPEG); err != nil {
		return err
	}
	return s.tx(func(db store, _ func(func())) error {
		if _, err := db.Insert("frames", Row{"ride_id": id, "n": n + 1, "at": max(0, f.At), "url": mask.URL(f.URL), "title": clean(mask.Text(f.Title), 200), "size": len(f.JPEG)}); err != nil {
			return err
		}
		_, err := db.Run("UPDATE rides SET frames=? WHERE id=?", n+1, id)
		return err
	})
}

func (s *service) keepFile(r Row, name string, b []byte, way string) error {
	id := r.I("id")
	if len(b) > wire.MostFile || s.a.DB.Int("SELECT COUNT(*) FROM files WHERE ride_id=?", id) >= mostKept {
		return nil
	}
	name = strings.Trim(strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, clean(name, 100)), ". ")
	if name == "" {
		name = "file"
	}
	n, err := s.a.DB.Insert("files", Row{"workspace_id": r.I("workspace_id"), "ride_id": id, "name": name, "size": len(b), "way": way, "created_at": s.now()})
	if err != nil {
		return err
	}
	if err := s.put("ride", id, "f"+strconv.FormatInt(n, 10), b); err != nil {
		_, _ = s.a.DB.Run("DELETE FROM files WHERE id=?", n)
		return err
	}
	s.changed(r)
	return nil
}

// attach sends a file for saving. A browser never shows it as a page of this server.
func attach(c *ctx, name string, b []byte) error {
	h := c.W.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "no-store")
	_, err := c.W.Write(b)
	return err
}

func show(c *ctx, kind string, b []byte) error {
	h := c.W.Header()
	h.Set("Content-Type", kind)
	h.Set("Cache-Control", "private, max-age=600")
	_, err := c.W.Write(b)
	return err
}

// cell keeps spreadsheet programs from running a text as a formula.
func cell(s string) string {
	t := strings.TrimLeft(s, " \t\r\n\u00a0\ufeff\u3000")
	if t != "" && strings.ContainsRune("=+-@＝＋－＠|%", []rune(t)[0]) {
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return "'" + s
		}
	}
	return s
}

func table(w io.Writer, head []string, rows [][]string) error {
	cw := csv.NewWriter(w)
	_ = cw.Write(head)
	for _, r := range rows {
		for i := range r {
			r[i] = cell(r[i])
		}
		_ = cw.Write(r)
	}
	cw.Flush()
	return cw.Error()
}

func (s *service) lineRows(id int64) ([][]string, error) {
	rs, err := s.a.DB.All("SELECT at,kind,text,detail FROM lines WHERE ride_id=? ORDER BY id", id)
	out := [][]string{}
	for _, r := range rs {
		out = append(out, []string{fmt.Sprintf("%.1f", float64(r.I("at"))/1000), r.S("kind"), r.S("text"), r.S("detail")})
	}
	return out, err
}

var lineHead = []string{"second", "kind", "text", "detail"}

func (s *service) recordRoutes(read func(string, string, func(*ctx, Row) error)) {
	a := s.a
	read("pictures/{n}", "viewer", func(c *ctx, r Row) error {
		n := c.ID("n")
		if a.DB.Int("SELECT COUNT(*) FROM frames WHERE ride_id=? AND n=?", r.I("id"), n) == 0 {
			return platform.ErrNotFound
		}
		b, err := s.take("ride", r.I("id"), "p"+strconv.FormatInt(n, 10))
		if err != nil {
			return err
		}
		return show(c, "image/jpeg", b)
	})
	read("files/{n}", "viewer", func(c *ctx, r Row) error {
		f, err := got(a.DB.One("SELECT * FROM files WHERE id=? AND ride_id=?", c.ID("n"), r.I("id")))
		if err != nil {
			return err
		}
		b, err := s.take("ride", r.I("id"), "f"+f.S("id"))
		if err != nil {
			return err
		}
		return attach(c, f.S("name"), b)
	})
	read("lines.csv", "viewer", func(c *ctx, r Row) error {
		rows, err := s.lineRows(r.I("id"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c.W.Header().Set("Content-Disposition", `attachment; filename="session-`+r.S("id")+`.csv"`)
		return table(c.W, lineHead, rows)
	})
	read("record.zip", "viewer", func(c *ctx, r Row) error {
		rows, err := s.lineRows(r.I("id"))
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT * FROM frames WHERE ride_id=? ORDER BY n", r.I("id"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "application/zip")
		c.W.Header().Set("Content-Disposition", `attachment; filename="session-`+r.S("id")+`.zip"`)
		z := zip.NewWriter(c.W)
		at := time.Unix(r.I("created_at"), 0).UTC()
		add := func(name string) (io.Writer, error) {
			return z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
		}
		w, err := add("session.json")
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, js(s.publicRide(r))); err != nil {
			return nil //nolint:nilerr // the reader has gone
		}
		if w, err = add("lines.csv"); err != nil {
			return err
		}
		if table(w, lineHead, rows) != nil {
			return nil
		}
		names := [][]string{}
		for _, f := range fs {
			b, err := s.take("ride", r.I("id"), "p"+f.S("n"))
			if err != nil {
				continue
			}
			n := fmt.Sprintf("pictures/%04d.jpg", f.I("n"))
			names = append(names, []string{n, fmt.Sprintf("%.1f", float64(f.I("at"))/1000), f.S("url"), f.S("title")})
			if w, err = add(n); err != nil {
				return err
			}
			if _, err := w.Write(b); err != nil {
				return nil //nolint:nilerr // the reader has gone
			}
		}
		if w, err = add("pictures.csv"); err != nil {
			return err
		}
		if table(w, []string{"file", "second", "address", "title"}, names) != nil {
			return nil
		}
		return z.Close()
	})
}

// wipe deletes the recording of a session. The session itself stays in the list, for the bill.
func (s *service) wipe(id int64) error {
	for _, t := range []string{"lines", "frames", "files"} {
		if _, err := s.a.DB.Run("DELETE FROM "+t+" WHERE ride_id=?", id); err != nil {
			return err
		}
	}
	s.drop("ride", id)
	_, err := s.a.DB.Run("UPDATE rides SET trimmed=1,frames=0 WHERE id=?", id)
	return err
}

// forget deletes recordings, results and profiles whose time is over.
func (s *service) forget() {
	now := s.now()
	const keep = "COALESCE((SELECT keep_days FROM prefs p WHERE p.workspace_id=%s.workspace_id),30)*86400"
	rs, err := s.a.DB.All("SELECT id FROM rides WHERE ended_at>0 AND trimmed=0 AND ended_at<?-"+fmt.Sprintf(keep, "rides")+" LIMIT 2000", now)
	if err == nil {
		for _, r := range rs {
			if err = s.wipe(r.I("id")); err != nil {
				break
			}
		}
	}
	if err == nil {
		rs, err = s.a.DB.All("SELECT id FROM calls WHERE ended_at>0 AND ended_at<?-"+fmt.Sprintf(keep, "calls")+" LIMIT 5000", now)
		for _, r := range rs {
			s.drop("call", r.I("id"))
			if _, err = s.a.DB.Run("DELETE FROM calls WHERE id=?", r.I("id")); err != nil {
				break
			}
		}
	}
	for _, q := range []string{
		"UPDATE profiles SET jar='',cookies=0 WHERE jar<>'' AND lent=0 AND ends_at<?",
		"DELETE FROM alarms WHERE ended_at>0 AND ended_at<?-90*86400",
		"DELETE FROM snaps WHERE last_at<?-400*86400",
	} {
		if err == nil {
			_, err = s.a.DB.Run(q, now)
		}
	}
	if err == nil {
		err = s.orphans()
	}
	if err != nil {
		slog.Error("cleaning", "err", err)
	}
}

// orphans deletes folders whose record is gone, for example because a workspace was deleted.
func (s *service) orphans() error {
	es, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range es {
		k, n, _ := strings.Cut(e.Name(), "-")
		id, err := strconv.ParseInt(n, 10, 64)
		t := map[string]string{"ride": "rides", "call": "calls"}[k]
		if err != nil || t == "" {
			continue
		}
		r, err := s.a.DB.One("SELECT id FROM "+t+" WHERE id=?", id)
		if err != nil {
			return err
		}
		if r == nil {
			s.drop(k, id)
		}
	}
	return nil
}
