package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Media struct{ Name, Alt string }

var mediaName = regexp.MustCompile("^[A-Z2-7a-z0-9]+[.](jpg|png)$")

func (a *App) library() []Media {
	rows, err := a.db.Query("SELECT name,alt FROM media ORDER BY rowid DESC")
	check(err)
	defer rows.Close()
	var out []Media
	for rows.Next() {
		var m Media
		check(rows.Scan(&m.Name, &m.Alt))
		out = append(out, m)
	}
	check(rows.Err())
	return out
}
func (a *App) tagList(publicOnly bool) ([]string, map[string]int) {
	query := "SELECT json_extract(content,'$.Tags') FROM entries"
	if publicOnly {
		query += " WHERE published=1"
	}
	rows, err := a.db.Query(query)
	check(err)
	defer rows.Close()
	counts := map[string]int{}
	var labels []string
	for rows.Next() {
		var s string
		check(rows.Scan(&s))
		for _, t := range (Entry{Tags: s}).Labels() {
			counts[t]++
			if counts[t] == 1 {
				labels = append(labels, t)
			}
		}
	}
	check(rows.Err())
	sort.Strings(labels)
	return labels, counts
}
func (a *App) media(w http.ResponseWriter, r *http.Request, p Page, pw string) {
	name := strings.TrimPrefix(r.URL.Path, "/media/")
	if !mediaName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if !a.signedIn(r.Context(), pw) && p.S.Logo != name && p.S.Favicon != name {
		var live bool
		check(a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM entries WHERE published=1 AND (instr(json_extract(content,'$.Body'),?)>0 OR json_extract(content,'$.Preview.Image')=?))", "/media/"+name, name).Scan(&live))
		if !live {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeFile(w, r, filepath.Join(a.dir, "uploads", name))
}
func (a *App) upload(w http.ResponseWriter, r *http.Request) {
	name := r.PostFormValue("name")
	alt := strings.TrimSpace(r.PostFormValue("alt"))
	if name != "" {
		if !mediaName.MatchString(name) {
			http.Error(w, "Bad filename", 400)
			return
		}
		if r.PostFormValue("action") == "delete" {
			var used bool
			check(a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM entries WHERE instr(content,?)) OR EXISTS(SELECT 1 FROM settings WHERE instr(config,?))", name, name).Scan(&used))
			if used {
				http.Error(w, "Remove references to this image before deleting it.", 409)
				return
			}
			check(os.Remove(filepath.Join(a.dir, "uploads", name)))
			_, err := a.db.Exec("DELETE FROM media WHERE name=?", name)
			check(err)
		} else if alt != "" {
			_, err := a.db.Exec("UPDATE media SET alt=? WHERE name=?", alt, name)
			check(err)
		}
		http.Redirect(w, r, "/admin/media", 303)
		return
	}
	f, _, err := r.FormFile("image")
	if err != nil || alt == "" {
		http.Error(w, "Choose an image and provide alt text", 400)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (10<<20)+1))
	if err != nil || len(data) > 10<<20 {
		http.Error(w, "Image exceeds 10 MiB", 413)
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 12000 || cfg.Height > 12000 || cfg.Width*cfg.Height > 20000000 || (format != "png" && format != "jpeg") {
		http.Error(w, "Choose a valid PNG or JPEG up to 20 megapixels", 400)
		return
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		http.Error(w, "Invalid image", 400)
		return
	}
	var buf bytes.Buffer
	name = random()
	if format == "png" {
		name += ".png"
		check(png.Encode(&buf, img))
	} else {
		name += ".jpg"
		check(jpeg.Encode(&buf, img, &jpeg.Options{Quality: 91}))
	}
	check(os.WriteFile(filepath.Join(a.dir, "uploads", name), buf.Bytes(), 0600))
	_, err = a.db.Exec("INSERT INTO media VALUES(?,?)", name, alt)
	check(err)
	if r.PostFormValue("inline") == "1" {
		sendJSON(w, Media{name, alt})
		return
	}
	http.Redirect(w, r, "/admin/media", 303)
}
func validLink(s string) bool {
	if strings.ContainsAny(s, "\\\r\n\t ") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "mailto" {
		m, err := mail.ParseAddress(u.Opaque)
		return err == nil && m.Address == u.Opaque && u.RawQuery == ""
	}
	if u.Scheme == "" {
		return strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//")
	}
	return (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
}
func (a *App) configure(w http.ResponseWriter, r *http.Request, p Page) {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	s := Settings{Name: v("name"), Bio: v("bio"), Base: strings.TrimSuffix(v("base"), "/"), Zone: v("zone"), Logo: v("logo"), Favicon: v("favicon"), Theme: v("theme"), Font: v("font"), Light: v("light"), Dark: v("dark"), CSS: v("css"), RSS: v("rss") != "", Limit: int(number(v("limit"))), X: v("x"), Substack: v("substack"), Webhook: v("webhook")}
	bad := func(msg string) { http.Error(w, msg, 400) }
	if p.BaseLocked {
		s.Base = p.S.Base
	}
	if !validBase(s.Base) || s.Name == "" || s.Limit < 1 || s.Limit > 100000 {
		bad("Check site name, base URL and threshold")
		return
	}
	if _, err := time.LoadLocation(s.Zone); err != nil || s.Zone == "" {
		bad("Unknown time zone")
		return
	}
	if !regexp.MustCompile("^(Roboto|Rokkitt|system-ui)$").MatchString(s.Font) || !regexp.MustCompile("^(light|dark|system)$").MatchString(s.Theme) || !regexp.MustCompile("^(#[0-9A-Fa-f]{6}){2}$").MatchString(s.Light+s.Dark) {
		bad("Invalid theme")
		return
	}
	for _, n := range []string{s.Logo, s.Favicon} {
		if n != "" && !mediaName.MatchString(n) {
			bad("Invalid image")
			return
		}
	}
	if s.Webhook != "" && (!validLink(s.Webhook) || !strings.HasPrefix(s.Webhook, "https://")) {
		bad("Webhooks require HTTPS")
		return
	}
	for i, label := range r.PostForm["label"] {
		if strings.TrimSpace(label) == "" {
			continue
		}
		get := func(k string) string {
			if i >= len(r.PostForm[k]) {
				return ""
			}
			return strings.TrimSpace(r.PostForm[k][i])
		}
		l := Link{label, get("url"), get("icon"), get("visible") == "yes"}
		if !validLink(l.URL) || !regexp.MustCompile("^(palette|code-xml|briefcase-business|at-sign|mail)?$").MatchString(l.Icon) {
			bad(fmt.Sprintf("Check link %d", i+1))
			return
		}
		s.Links = append(s.Links, l)
	}
	_, err := a.db.Exec("UPDATE settings SET config=?", encode(s))
	check(err)
	http.Redirect(w, r, "/admin/settings?saved", 303)
}

// Tag edits and search index updates must become visible together.
func (a *App) renameTag(old, newName string) error {
	replacement := slug(newName)
	if old == "" || old != slug(old) || newName != "" && replacement == "" {
		return fmt.Errorf("invalid tag")
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id FROM entries WHERE instr(', '||json_extract(content,'$.Tags')||', ',?)>0", ", "+old+", ")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		e, err := get(tx, "id=?", id)
		if err != nil {
			return err
		}
		labels := e.Labels()
		for i, l := range labels {
			if l == old {
				labels[i] = replacement
			}
		}
		e.Tags = tags(strings.Join(labels, ","))
		e.Modified = time.Now().UnixMicro()
		if _, err = tx.Exec("UPDATE entries SET content=? WHERE id=?", encode(e), id); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE search SET tags=? WHERE rowid=?", e.Tags, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
