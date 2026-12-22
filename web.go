package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

type Page struct {
	RelatedPosts                                                                 []Entry
	Today                                                                        string
	RankedTags                                                                   []string
	TagCounts                                                                    map[string]int
	Months                                                                       []archiveMonth
	OpenMonth                                                                    string
	PreviewURL                                                                   string
	SecurityMessage                                                              string
	BaseLocked                                                                   bool
	Blank                                                                        Link
	S                                                                            Settings
	Title, Description, Canonical, Mode, CSRF, Next, Query, Tag, Filter, Message string
	E                                                                            Entry
	Cards                                                                        []Card
	Media                                                                        []Media
	Jobs                                                                         []Job
	Tags                                                                         []string
	Admin, Ready                                                                 bool
}

func (e Entry) PublishedISO() string {
	return time.UnixMicro(e.Published).UTC().Format(time.RFC3339)
}

type EntryActions struct {
	Entry
	CSRF string
}

func (Page) TagName(tag string) string {
	switch tag {
	case "ai":
		return "AI"
	case "":
		return ""
	}
	return strings.ToUpper(tag[:1]) + strings.ReplaceAll(tag[1:], "-", " ")
}

func (p Page) Actions(e Entry) EntryActions {
	return EntryActions{Entry: e, CSRF: p.CSRF}
}

var views = template.Must(template.New("").Funcs(template.FuncMap{
	"markdown": markdown, "plain": plain, "excerpt": func(s string) string { r := []rune(s); return string(r[:min(len(r), 140)]) },
	"plus": func(i int) int { return i + 1 },
}).ParseFS(files, "templates/*.html"))

func render(w http.ResponseWriter, t string, p Page, status int) {
	var b bytes.Buffer
	check(views.ExecuteTemplate(&b, t, p))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}
func sendJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(encode(v)))
}
func random() string { return rand.Text() }
func derive(password, salt string) string {
	return base64.RawStdEncoding.EncodeToString(argon2.IDKey([]byte(password), []byte(salt), 3, 64*1024, 2, 32))
}
func hash(p string) string  { s := random(); return s + "." + derive(p, s) }
func same(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// A new password has a new random salt, invalidating every earlier session.
func (a *App) signedIn(ctx context.Context, encoded string) bool {
	salt, _, ok := strings.Cut(encoded, ".")
	return ok && same(a.sessions.GetString(ctx, "auth"), salt)
}
func (a *App) signIn(ctx context.Context, encoded string) {
	salt, _, _ := strings.Cut(encoded, ".")
	check(a.sessions.RenewToken(ctx))
	a.sessions.Put(ctx, "auth", salt)
	a.sessions.Put(ctx, "csrf", random())
}
func matchesPassword(encoded, password string) bool {
	salt, want, ok := strings.Cut(encoded, ".")
	return ok && len(password) >= 12 && len(password) <= 1024 && same(want, derive(password, salt))
}
func (a *App) changePassword(r *http.Request, pw string) string {
	current, next, confirm := r.PostFormValue("current"), r.PostFormValue("newPassword"), r.PostFormValue("confirmPassword")
	if utf8.RuneCountInString(next) < 12 || len(next) > 1024 || strings.TrimSpace(next) == "" {
		return "Use at least 12 characters for your new password."
	}
	if !same(next, confirm) {
		return "The new passwords don’t match."
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !a.limits.allow("password:" + ip) {
		return "Too many attempts. Try again in five minutes."
	}
	select {
	case a.authSlots <- struct{}{}:
		defer func() { <-a.authSlots }()
	default:
		return "The server is busy. Try again shortly."
	}
	if !matchesPassword(pw, current) {
		return "Your current password is incorrect."
	}
	if same(next, current) {
		return "Choose a password different from your current password."
	}
	updated := hash(next)
	res, err := a.db.Exec("UPDATE settings SET password=? WHERE id=1 AND password=?", updated, pw)
	check(err)
	n, err := res.RowsAffected()
	check(err)
	if n != 1 {
		return "Your password changed in another session. Sign in again."
	}
	a.signIn(r.Context(), updated)
	return "Password updated. Other sessions have been signed out."
}

type window struct {
	count int
	until time.Time
}
type throttle struct {
	sync.Mutex
	attempts map[string]window
	hosted   func(string) bool
}

func (t *throttle) allow(ip string) bool {
	if t.hosted != nil {
		return t.hosted(ip)
	}
	t.Lock()
	defer t.Unlock()
	if t.attempts == nil {
		t.attempts = map[string]window{}
	}
	now := time.Now()
	for k, v := range t.attempts {
		if now.After(v.until) {
			delete(t.attempts, k)
		}
	}
	v := t.attempts[ip]
	if v.count >= 6 || len(t.attempts) > 10000 {
		return false
	}
	if v.count == 0 {
		v.until = now.Add(5 * time.Minute)
	}
	v.count++
	t.attempts[ip] = v
	return true
}
func validBase(v string) bool {
	u, err := url.Parse(v)
	return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}
func (a *App) routes(base string) http.Handler {
	mux := http.NewServeMux()
	assets, err := fs.Sub(files, "static")
	check(err)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { check(a.db.Ping()); fmt.Fprintln(w, "ok") })
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, pw, err := a.settings()
		check(err)
		if base != "" {
			s.Base = strings.TrimSuffix(base, "/")
		}
		if len(r.URL.RawQuery) > 8192 {
			http.Error(w, "Query too long", 414)
			return
		}
		p := Page{BaseLocked: base != "", S: s, Ready: pw != "", Description: s.Bio, Canonical: s.Base + r.URL.EscapedPath(), Query: r.URL.Query().Get("q")}
		if (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) || strings.HasPrefix(r.URL.Path, "/media/") {
			sessions := *a.sessions
			sessions.Cookie.Secure = strings.HasPrefix(s.Base, "https://")
			sessions.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/media/") {
					a.media(w, r, p, pw)
					return
				}
				a.admin(w, r, p, pw)
			})).ServeHTTP(w, r)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method", 405)
			return
		}
		w.Header().Add("Vary", "Cookie")
		if cookie, err := r.Cookie(a.sessions.Cookie.Name); err == nil {
			ctx, err := a.sessions.Load(r.Context(), cookie.Value)
			if err == nil && a.signedIn(ctx, pw) {
				p.CSRF = a.sessions.GetString(ctx, "csrf")
			}
		}
		a.public(w, r, p)
	})
	mux.Handle("/", handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if e := recover(); e != nil {
				slog.Error("request failed", "type", fmt.Sprintf("%T", e))
				http.Error(w, "Unable to process request", 500)
			}
		}()
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; img-src 'self' https: http:; style-src 'self' 'unsafe-inline'")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "private, no-store")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
		mux.ServeHTTP(w, r)
	})
}
func (a *App) public(w http.ResponseWriter, r *http.Request, p Page) {
	path := r.URL.Path
	q := r.URL.Query()
	missing := func() { p.Title = "Page unavailable"; p.Mode = "missing"; render(w, "layout", p, 404) }
	kind := ""
	if path == "/archive" || strings.HasPrefix(path, "/archive/") {
		month := strings.TrimPrefix(strings.TrimPrefix(path, "/archive"), "/")
		if !a.archive(w, r, p, month) {
			missing()
		}
		return
	}
	switch path {
	case "/":
		http.Redirect(w, r, "/blog", 301)
		return
	case "/favicon.ico":
		w.WriteHeader(204)
		return
	case "/theme.css":
		w.Header().Set("Content-Type", "text/css")
		fmt.Fprintf(w, "body{--text:light-dark(%s,%s);font-family:%s,system-ui,sans-serif}%s", p.S.Light, p.S.Dark, p.S.Font, p.S.CSS)
		return
	case "/blog":
		p.Mode = "blog"
		p.Title = "Writing"
	case "/notes":
		p.Mode = "notes"
		p.Title = "Writing - Notes"
		kind = "note"
	case "/posts":
		p.Mode = "posts"
		p.Title = "Writing - Posts"
		kind = "post"
	case "/tags":
		p.Mode = "tags"
		p.Title = "Writing - Tags"
		p.Tags, p.TagCounts = a.tagList(true)
		render(w, "layout", p, 200)
		return
	case "/search":
		p.Mode = "search"
		p.Title = "Search"
		p.Canonical += "?q=" + url.QueryEscape(p.Query)
	case "/feed.xml", "/notes/feed.xml", "/posts/feed.xml", "/feed.json", "/sitemap.xml", "/robots.txt":
		a.feeds(w, path, p.S)
		return
	case "/api/v1/entries":
		kind = q.Get("type")
		if kind == "notes" || kind == "posts" {
			kind = strings.TrimSuffix(kind, "s")
		}
		items, next := a.list(kind, q.Get("tag"), p.Query, q.Get("cursor"), "", 20)
		var results = []map[string]any{}
		for _, e := range items {
			c := card(e, p.S.Limit)
			results = append(results, map[string]any{"id": e.ID, "number": e.Number, "type": e.Kind, "url": p.S.Base + e.Path(), "published": time.UnixMicro(e.Published).UTC(), "tags": e.Labels(), "html": c.Full, "preview": c.Short, "link_preview": e.Preview})
		}
		sendJSON(w, map[string]any{"entries": results, "next_cursor": next})
		return
	default:
		key := strings.TrimPrefix(path, "/")
		if tag, ok := strings.CutPrefix(key, "tags/"); ok && tag != "" && !strings.Contains(tag, "/") {
			p.Mode = "tag"
			p.Tag = tag
			p.Title = "#" + tag
			break
		}
		// Numeric shortcuts share the sequence, but typed paths must match the entry.
		expectedKind := ""
		if rest, ok := strings.CutPrefix(key, "n/"); ok {
			key, expectedKind = rest, "note"
		} else if rest, ok := strings.CutPrefix(key, "p/"); ok {
			key, expectedKind = rest, "post"
		}
		if key == "" || strings.Contains(key, "/") {
			missing()
			return
		}
		var e Entry
		var err error
		if numericSlug.MatchString(key) {
			n, parseErr := strconv.ParseInt(key, 10, 64)
			if parseErr != nil || key[0] == '0' {
				missing()
				return
			}
			e, err = get(a.db, "published=1 AND id=(SELECT entry FROM permalinks WHERE number=?)", n)
		} else {
			e, err = get(a.db, "published=1 AND kind='post' AND slug=?", key)
		}
		if err == sql.ErrNoRows {
			missing()
			return
		}
		check(err)
		if expectedKind != "" && e.Kind != expectedKind {
			missing()
			return
		}
		p.Canonical = p.S.Base + e.Path()
		p.E = e
		p.Title = e.Title
		p.Description = e.Description
		if e.Kind == "post" && p.Description == "" {
			p.Description = viewsExcerpt(e.Body)
		}
		if e.Kind == "note" {
			p.Title = "Note · " + e.Date(p.S.Zone)
			p.Description = viewsExcerpt(e.Body)
		}
		p.RelatedPosts = a.relatedPosts(e)
		p.Mode = "detail"
		render(w, "layout", p, 200)
		return
	}
	if p.Mode != "search" {
		p.Query = ""
	}
	if p.Mode != "search" || strings.TrimSpace(p.Query) != "" {
		entries, next := a.list(kind, p.Tag, p.Query, q.Get("cursor"), "", 20)
		p.Next = nextURL(r.URL, next)
		for _, e := range entries {
			p.Cards = append(p.Cards, card(e, p.S.Limit))
		}
	}
	if q.Get("partial") == "1" {
		render(w, "batch", p, 200)
		return
	}
	render(w, "layout", p, 200)
}
func viewsExcerpt(s string) string {
	text := strings.Join(strings.Fields(plain(markdown(s))), " ")
	r := []rune(text)
	if len(r) <= 180 {
		return text
	}
	cut := string(r[:179])
	if i := strings.LastIndexByte(cut, ' '); i > 0 && r[179] != ' ' {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "…"
}
func (a *App) admin(w http.ResponseWriter, r *http.Request, p Page, pw string) {
	w.Header().Set("X-Robots-Tag", "noindex")
	ctx := r.Context()
	path := r.URL.Path
	redirect := func(to string) { http.Redirect(w, r, to, 303) }
	post := r.Method == "POST"
	if !post && r.Method != "GET" {
		http.Error(w, "method", 405)
		return
	}
	if path == "/admin/setup" && p.Ready {
		http.NotFound(w, r)
		return
	}
	if p.Ready && path != "/admin/login" && !a.signedIn(ctx, pw) {
		redirect("/admin/login")
		return
	}
	if !p.Ready && path != "/admin/setup" {
		redirect("/admin/setup")
		return
	}
	p.Admin = true
	p.CSRF = a.sessions.GetString(ctx, "csrf")
	if p.CSRF == "" {
		p.CSRF = random()
		a.sessions.Put(ctx, "csrf", p.CSRF)
	}
	if post {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(12 << 20); err != nil {
				http.Error(w, "Invalid upload", 400)
				return
			}
		} else if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", 400)
			return
		}
		if !same(p.CSRF, r.PostFormValue("csrf")) {
			http.Error(w, "Invalid CSRF token. Reload the page.", 403)
			return
		}
	}
	v := r.PostFormValue
	if path == "/admin/setup" || path == "/admin/login" {
		p.Mode = "login"
		p.Title = "Sign in"
		if !p.Ready {
			p.Title = "Create your administrator password"
		}
		if !post {
			render(w, "layout", p, 200)
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !a.limits.allow(ip) {
			http.Error(w, "Please wait five minutes", 429)
			return
		}
		select {
		case a.authSlots <- struct{}{}:
			defer func() { <-a.authSlots }()
		default:
			http.Error(w, "Sign in busy, please retry", 429)
			return
		}
		password := v("password")
		ok := false
		if len(password) >= 12 && len(password) <= 1024 {
			if !p.Ready {
				if same(a.token, v("token")) && time.Now().Before(a.expires) {
					pw = hash(password)
					res, err := a.db.Exec("INSERT OR IGNORE INTO settings VALUES(1,?,?)", encode(p.S), pw)
					check(err)
					n, err := res.RowsAffected()
					check(err)
					ok = n == 1
					if ok {
						_ = os.Remove(filepath.Join(a.dir, "setup-token"))
					}
				}
			} else {
				ok = matchesPassword(pw, password)
			}
		}
		if !ok {
			p.Message = "Check your credentials or restart for a fresh setup token."
			render(w, "layout", p, 401)
			return
		}
		a.signIn(ctx, pw)
		redirect("/admin")
		return
	}

	p.Mode = "admin"
	p.Title = "Writing"
	if post {
		switch path {
		case "/admin/password":
			message := a.changePassword(r, pw)
			a.sessions.Put(ctx, "securityMessage", message)
			redirect("/admin/settings#security")
		case "/admin/logout":
			check(a.sessions.Destroy(ctx))
			redirect("/admin/login")
		case "/admin/link-preview":
			p.E = Entry{ID: number(v("id")), Body: v("body"), Description: v("description"), HiddenURL: v("hiddenURL")}
			p.PreviewURL = a.preparePreview(ctx, &p.E, true)
			render(w, "preview-control", p, 200)
		case "/admin/preview":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, markdown(v("body")))
		case "/admin/save":
			e := Entry{ID: number(v("id")), Modified: number(v("modified")), Kind: v("kind"), Title: strings.TrimSpace(v("title")), Body: v("body"), Slug: v("slug"), Description: strings.TrimSpace(v("description")), Social: strings.TrimSpace(v("social")), Tags: v("tags")}
			action := v("action")
			if !regexp.MustCompile("^(delete|draft|update|publish|unpublish)$").MatchString(action) {
				http.Error(w, "Unknown action", 400)
				return
			}
			if action == "publish" || action == "update" || action == "draft" {
				e.PublishDate = v("publishDate")
				e.HiddenURL = v("hiddenURL")
				a.preparePreview(ctx, &e, action != "draft")
			}
			if err := a.save(&e, action, r.PostForm["dest"], p.S); err != nil {
				if err == errPublishDate {
					http.Error(w, "Choose a valid publication date no later than today in "+p.S.Zone+".", http.StatusBadRequest)
					return
				}
				slog.Warn("save rejected", "type", fmt.Sprintf("%T", err))
				http.Error(w, "Could not save. Check the required fields and reload if another tab edited this entry.", 409)
				return
			}
			if v("auto") == "1" {
				sendJSON(w, e)
				return
			}
			if action == "delete" && v("from") == "entry" {
				redirect("/blog")
			} else if action == "draft" || action == "update" {
				redirect(fmt.Sprintf("/admin/edit?id=%d&saved=1", e.ID))
			} else {
				redirect("/admin")
			}
		case "/admin/tags":
			if err := a.renameTag(v("old"), v("new")); err != nil {
				http.Error(w, "Check tag names", 400)
				return
			}
			redirect("/admin")
		case "/admin/settings":
			a.configure(w, r, p)
		case "/admin/media":
			a.upload(w, r)
		case "/admin/retry":
			_, err := a.db.Exec("UPDATE jobs SET status='pending',due=0,attempts=0 WHERE event=? AND status IN ('failed','needs review') AND entry IN (SELECT id FROM entries WHERE published=1)", v("event"))
			check(err)
			redirect("/admin/settings")
		default:
			http.NotFound(w, r)
		}
		return
	}
	q := r.URL.Query()
	switch path {
	case "/admin":
		p.Filter = q.Get("status")
		if p.Filter == "" {
			p.Filter = "all"
		}
		p.Tag = q.Get("tag")
		entries, next := a.list("", p.Tag, p.Query, q.Get("cursor"), p.Filter, 30)
		for _, e := range entries {
			p.Cards = append(p.Cards, Card{Entry: e})
		}
		p.Next = nextURL(r.URL, next)
		p.Tags, p.TagCounts = a.tagList(false)
		p.RankedTags = append([]string(nil), p.Tags...)
		sort.SliceStable(p.RankedTags, func(i, j int) bool { return p.TagCounts[p.RankedTags[i]] > p.TagCounts[p.RankedTags[j]] })
	case "/admin/edit":
		p.Mode = "edit"
		p.E.Kind = "note"
		if q.Get("kind") == "post" {
			p.E.Kind = "post"
		}
		if q.Get("id") != "" {
			e, err := get(a.db, "id=?", number(q.Get("id")))
			if err != nil {
				http.NotFound(w, r)
				return
			}
			p.E = e
		}
		loc, err := time.LoadLocation(p.S.Zone)
		if err != nil {
			loc = time.UTC
		}
		p.Today = time.Now().In(loc).Format(time.DateOnly)
		if p.E.Published != 0 && p.E.PublishDate == "" {
			p.E.PublishDate = time.UnixMicro(p.E.Published).In(loc).Format(time.DateOnly)
		}
		p.Title = p.E.Type()
		p.PreviewURL = firstLink(p.E)
		p.Media = a.library()
		if q.Get("saved") == "1" {
			p.Message = "Saved"
		}
	case "/admin/settings":
		p.Mode = "settings"
		p.Title = "Site settings"
		p.SecurityMessage = a.sessions.PopString(ctx, "securityMessage")
		p.Jobs = a.jobs()
		p.Media = a.library()
		if q.Has("saved") {
			p.Message = "Settings saved"
		}
	case "/admin/media":
		p.Mode = "media"
		p.Title = "Media"
		p.Media = a.library()
	default:
		http.NotFound(w, r)
		return
	}
	render(w, "layout", p, 200)
}
func number(s string) int64 { i, _ := strconv.ParseInt(s, 10, 64); return i }
