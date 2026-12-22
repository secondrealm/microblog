package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func testApp(t *testing.T) *App {
	a := openApp(t.TempDir())
	t.Cleanup(func() { a.db.Close() })
	a.key = "mock"
	a.secret = "test"
	a.token = random()
	a.expires = time.Now().Add(time.Minute)
	return a
}
func require(t *testing.T, ok bool, args ...any) {
	t.Helper()
	if !ok {
		t.Fatal(args...)
	}
}
func TestThreshold(t *testing.T) {
	emoji := "👩🏾‍💻"
	for _, kind := range []string{"note", "post"} {
		for _, amount := range []int{419, 420, 421} {
			s := strings.Repeat(emoji, amount)
			c := card(Entry{Kind: kind, Body: "**[" + s + "](https://example.org)**", Description: s}, 420)
			require(t, (c.Short != "") == (amount > 420), kind, amount)
			if amount > 420 {
				require(t, plain(c.Short) == strings.Repeat(emoji, 420)+"…", "split grapheme")
				if kind == "note" {
					require(t, strings.Contains(string(c.Short), "</a></strong>"), "broken link")
				}
			}
		}
	}
	c := card(Entry{Kind: "note", Body: "**a** & [b](https://example.org)cd"}, 5)
	require(t, plain(c.Short) == "a & b…", c.Short)
	require(t, !strings.Contains(string(markdown("<script>alert(1)</script>\n\n[x](javascript:foo)")), "<script>"), "unsafe markdown")
}
func TestTimeline(t *testing.T) {
	a := testApp(t)
	s := defaults()
	for i := 0; i < 55; i++ {
		e := Entry{Kind: []string{"note", "post"}[i%2], Title: "A title", Body: "unicorn", Tags: "cat, Fruit", Description: "social", Slug: "slug"}
		check(a.save(&e, "publish", nil, s))
	}
	result, cursor := a.list("", "", "", "", "", 20)
	require(t, len(result) == 20 && cursor != "", "first page")
	e := Entry{Kind: "note", Body: "new"}
	check(a.save(&e, "publish", nil, s))
	for cursor != "" {
		var batch []Entry
		batch, cursor = a.list("", "", "", cursor, "", 20)
		result = append(result, batch...)
	}
	require(t, len(result) == 55, "count", len(result))
	for i, e := range result {
		require(t, e.ID == int64(55-i), "order")
	}
	x := result[0]
	old := x
	x.Body = "changed"
	x.Slug = "changed"
	check(a.save(&x, "update", nil, s))
	require(t, x.Published == old.Published && x.Slug == old.Slug, "permalink/date changed")
	require(t, a.save(&old, "draft", nil, s) != nil, "stale edit")
	check(a.save(&x, "unpublish", nil, s))
	matches, _ := a.list("note", "fruit", "unicorn", "", "", 100)
	require(t, len(matches) == 27, "search", len(matches))
	matches, _ = a.list("", "", "changed", "", "", 100)
	require(t, len(matches) == 0, "draft searchable")
	check(a.save(&x, "publish", nil, s))
	require(t, x.Published == old.Published, "republish")
	check(a.save(&x, "delete", nil, s))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := Entry{Kind: "note", Body: "parallel"}
			if err := a.save(&e, "publish", nil, s); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}
func TestHTTP(t *testing.T) {
	a := testApp(t)
	server := httptest.NewServer(a.routes(""))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(path string, v url.Values, status int) string {
		t.Helper()
		var res *http.Response
		var err error
		if v != nil {
			res, err = client.PostForm(server.URL+path, v)
		} else {
			res, err = client.Get(server.URL + path)
		}
		check(err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		check(err)
		require(t, res.StatusCode == status, path, res.StatusCode, string(b[:min(len(b), 150)]))
		return string(b)
	}
	csrf := func(s string) string {
		return regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(s)[1]
	}
	request("/admin", nil, 303)
	setup := request("/admin/setup", nil, 200)
	form := url.Values{"token": {a.token}, "password": {"test-password-123"}}
	request("/admin/setup", form, 403)
	form.Set("csrf", csrf(setup))
	request("/admin/setup", form, 303)
	request("/admin/setup", nil, 404)
	dashboard := request("/admin", nil, 200)
	form.Set("csrf", csrf(dashboard))
	request("/admin/save", url.Values{}, 403)
	request("/admin/password", url.Values{}, 403)
	for _, path := range []string{"/admin/settings", "/admin/edit?kind=post", "/admin/media"} {
		request(path, nil, 200)
	}
	request("/admin/logout", form, 303)
	request("/admin", nil, 303)
	form.Set("csrf", csrf(request("/admin/login", nil, 200)))
	request("/admin/login", form, 303)
	form.Set("csrf", csrf(request("/admin", nil, 200)))
	request("/admin/logout", form, 303)
	form.Set("csrf", csrf(request("/admin/login", nil, 200)))
	form.Set("password", "bad")
	for i := 0; i < 4; i++ {
		request("/admin/login", form, 401)
	}
	request("/admin/login", form, 429)
	d := Entry{Kind: "note", Body: "secretwords", Tags: "private"}
	check(a.save(&d, "draft", nil, defaults()))
	request(d.Path(), nil, 404)
	e := Entry{Kind: "post", Title: "Article title", Body: "Hello World", Description: "Only this", Tags: "news"}
	check(a.save(&e, "publish", nil, defaults()))
	for _, path := range []string{"/blog", "/search?q=secretwords", "/tags/private", "/archive", "/feed.xml", "/posts/feed.xml", "/notes/feed.xml", "/feed.json", "/sitemap.xml", "/api/v1/entries", "/robots.txt", e.Path()} {
		b := request(path, nil, 200)
		if !strings.Contains(path, "?") {
			require(t, !strings.Contains(b, "secretwords"), path)
		}
		if strings.HasSuffix(path, ".xml") {
			var x struct{}
			check(xml.Unmarshal([]byte(b), &x))
		}
		if path == "/blog" {
			hiddenTitle := `<h2 class="entry-title" hidden><a class="permalink" href="` + e.Path() + `">` + e.Title + `</a></h2>`
			require(t, strings.Contains(b, "Only this") && strings.Contains(b, hiddenTitle) && strings.Count(b, e.Title) == 1, "wrong feed text")
		}
		if path == "/posts/feed.xml" || path == "/feed.json" || path == "/sitemap.xml" {
			require(t, strings.Contains(b, defaults().Base+e.Path()), "missing link", path)
		}
		if path == "/search?q=secretwords" {
			require(t, !strings.Contains(b, "class=\"entry\""), "private search")
		}
	}
}
func TestDeliveries(t *testing.T) {
	for _, scenario := range []string{"webhook", "x", "substack", "rate", "error", "ambiguous", "retry", "graphql"} {
		t.Run(scenario, func(t *testing.T) {
			a := testApp(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				check(err)
				if scenario == "webhook" || scenario == "retry" {
					mac := hmac.New(sha256.New, []byte(a.secret))
					mac.Write(data)
					if r.Header.Get("X-Microblog-Signature") != fmt.Sprintf("sha256=%x", mac.Sum(nil)) || r.Header.Get("Idempotency-Key") == "" {
						t.Error("bad signature")
					}
				} else if r.Header.Get("Authorization") != "Bearer mock" || !strings.Contains(string(data), "createPost") || !strings.Contains(string(data), "channelId") {
					t.Error("missing Buffer fields")
				}
				switch scenario {
				case "rate":
					w.WriteHeader(429)
				case "retry":
					w.WriteHeader(503)
				case "error":
					w.WriteHeader(403)
				case "ambiguous":
					panic(http.ErrAbortHandler)
				case "graphql":
					fmt.Fprint(w, `{"data":{"createPost":{"message":"error"}}}`)
				default:
					fmt.Fprint(w, `{"data":{"createPost":{"post":{"id":"ok"}}}}`)
				}
			}))
			defer server.Close()
			s := defaults()
			s.X = "123"
			s.Substack = "456"
			s.Webhook = server.URL
			a.bufferURL = server.URL
			_, err := a.db.Exec("INSERT INTO settings VALUES(1,?,'test')", encode(s))
			check(err)
			dest := "x"
			if scenario == "webhook" || scenario == "retry" {
				dest = "webhook"
			} else if scenario == "substack" {
				dest = scenario
			}
			e := Entry{Kind: "post", Title: "Title", Description: "summary", Body: "private essay"}
			check(a.save(&e, "publish", []string{dest, dest}, s))
			check(a.save(&e, "update", []string{dest}, s))
			require(t, len(a.jobs()) == 1, "duplicate jobs")
			check(a.process(context.Background()))
			job := a.jobs()[0]
			want := map[string]string{"rate": "pending", "retry": "pending", "error": "failed", "ambiguous": "needs review", "graphql": "failed"}[scenario]
			if want == "" {
				want = "sent"
			}
			require(t, job.Status == want, job.Status, want)
			check(a.process(context.Background()))
			require(t, a.jobs()[0].Attempts == 1, "repeated prematurely")
		})
	}
}
func TestBackup(t *testing.T) {
	a := testApp(t)
	e := Entry{Kind: "note", Body: "portable"}
	check(a.save(&e, "publish", nil, defaults()))
	check(os.WriteFile(filepath.Join(a.dir, "uploads", "test.jpg"), []byte("image"), 0600))
	path := filepath.Join(t.TempDir(), "export")
	check(a.export(path))
	b, err := os.ReadFile(filepath.Join(path, "entries.json"))
	check(err)
	var entries []Entry
	check(json.Unmarshal(b, &entries))
	require(t, entries[0] == e, "export")
	check(a.db.Close())
	backup := filepath.Join(t.TempDir(), "backup")
	check(copyTree(a.dir, backup))
	other := openApp(backup)
	defer other.db.Close()
	restored, err := get(other.db, "id=?", e.ID)
	check(err)
	require(t, e == restored, "restore")
}

func TestUpgradeAndTags(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "legacy")
	a := openApp(dir)
	s := defaults()
	e := Entry{Kind: "note", Body: "A sample", Tags: "cobalt, gold", Slug: strings.Repeat("s", 80)}
	check(a.save(&e, "publish", nil, s))
	second := Entry{Kind: "note", Body: "A sample", Slug: e.Slug}
	check(a.save(&second, "publish", nil, s))
	locked := second.Slug
	second.Body = "Edited"
	check(a.save(&second, "update", nil, s))
	require(t, second.Slug == locked, "collision suffix changed")
	_, err := a.db.Exec("DROP TABLE permalinks; DROP INDEX scheduled_jobs; DROP INDEX filtered_timeline; DELETE FROM goose_db_version WHERE version_id>=2")
	check(err)
	check(a.db.Close())
	upgraded := openApp(dir)
	defer upgraded.db.Close()
	backups, err := filepath.Glob(dir + ".before-*/blog.db")
	check(err)
	require(t, len(backups) == 1, "missing pre-upgrade backup")
	var count int
	check(upgraded.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='scheduled_jobs'").Scan(&count))
	require(t, count == 1, "missing new index")
	check(upgraded.renameTag("cobalt", "blue"))
	items, _ := upgraded.list("", "blue", "blue", "", "", 20)
	require(t, len(items) == 1 && items[0].Published == e.Published && items[0].Slug == e.Slug, "migration lost metadata")
	check(upgraded.renameTag("blue", ""))
	items, _ = upgraded.list("", "", "blue", "", "", 20)
	require(t, len(items) == 0, "tag index stale")
}
func TestTransportAndValidation(t *testing.T) {
	a := testApp(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "https://example.org/admin/setup", nil)
	a.routes("https://example.org").ServeHTTP(rr, req)
	cookie := rr.Result().Cookies()[0]
	require(t, cookie.Secure && cookie.HttpOnly && cookie.SameSite == http.SameSiteStrictMode, "session flags")
	for _, bad := range []string{"//example.org", "javascript:alert(1)", "mailto:bad", "/\\external", "data:text/html,xxx"} {
		require(t, !validLink(bad), bad)
	}
	for _, valid := range []string{"/archive", "https://example.org", "mailto:hello@example.org"} {
		require(t, validLink(valid), valid)
	}
	for _, path := range []string{"/admin/preview", "/admin/settings", "/admin/edit", "/admin/media"} {
		rr := httptest.NewRecorder()
		a.routes("").ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		require(t, rr.Code == 303, "open admin route", path)
	}
}
func TestSocialText(t *testing.T) {
	link := "https://example.org/n/note"
	note := Entry{Kind: "note", Body: strings.Repeat("a", 280)}
	require(t, socialText(note, "x", link) == note.Body, "short note")
	note.Body += "b"
	text := socialText(note, "x", link)
	require(t, len([]rune(strings.TrimSuffix(text, link)))+23 <= 280 && strings.HasSuffix(text, link), "missing excerpt", text)
	require(t, socialText(note, "substack", link) == note.Body, "substack note")
	note.Body = strings.Repeat("e", 10001)
	require(t, len([]rune(socialText(note, "substack", link))) == 10000, "substack limit")
	post := Entry{Kind: "post", Body: "essay", Description: "abstract"}
	require(t, socialText(post, "x", link) == "abstract "+link, "post body syndicated")
}

func TestOutboxRecovery(t *testing.T) {
	a := testApp(t)
	failures := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failures == 0 {
			failures++
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"data":{"createPost":{"post":{"id":"published"}}}}`)
	}))
	defer server.Close()
	a.bufferURL = server.URL
	s := defaults()
	s.X = "channel"
	_, err := a.db.Exec("INSERT INTO settings VALUES(1,?,'test')", encode(s))
	check(err)
	e := Entry{Kind: "note", Body: "new"}
	check(a.save(&e, "draft", []string{"x"}, s))
	require(t, len(a.jobs()) == 0 && e.Selected("x"), "draft generated an event or lost its choice")
	check(a.save(&e, "publish", []string{"x"}, s))
	check(a.process(context.Background()))
	before := a.jobs()[0]
	require(t, before.Status == "pending", "expected rate limit")
	_, err = a.db.Exec("UPDATE jobs SET due=0")
	check(err)
	check(a.process(context.Background()))
	after := a.jobs()[0]
	require(t, after.Status == "sent" && after.Attempts == 2 && after.Event == before.Event, "retry identity")
	check(a.save(&e, "unpublish", nil, s))
	check(a.save(&e, "publish", []string{"x"}, s))
	require(t, len(a.jobs()) == 1 && a.jobs()[0].Attempts == 2, "unexpected re-send")
	_, err = a.db.Exec("UPDATE jobs SET status='sending'")
	check(err)
	check(a.db.Close())
	restored := openApp(a.dir)
	defer restored.db.Close()
	check(restored.process(context.Background()))
	require(t, restored.jobs()[0].Status == "needs review", "replayed interrupted send")
}

func TestSharedPermalinks(t *testing.T) {
	a := testApp(t)
	h := a.routes("")
	request := func(path string, status int) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require(t, w.Code == status && w.Header().Get("Location") == "", path, w.Code)
		return w.Body.String()
	}
	save := func(e *Entry, action string) { t.Helper(); check(a.save(e, action, nil, defaults())) }
	n := Entry{Kind: "note", Body: "A note"}
	save(&n, "draft")
	require(t, n.Number == 0, "draft took a number")
	p := Entry{Kind: "post", Title: "First essay", Body: "An essay", Description: "Example"}
	save(&p, "publish")
	save(&n, "publish")
	require(t, p.Number == 1 && p.Path() == "/p/first-essay" && n.Path() == "/n/2", "wrong paths")
	for _, path := range []string{"/1", "/p/1", "/p/first-essay", "/first-essay"} {
		require(t, strings.Contains(request(path, 200), `rel="canonical" href="`+defaults().Base+`/p/first-essay"`), path)
	}
	for _, path := range []string{"/2", "/n/2"} {
		require(t, strings.Contains(request(path, 200), `rel="canonical" href="`+defaults().Base+`/n/2"`), path)
	}
	for _, path := range []string{"/0", "/01", "/n/1", "/n/a-note", "/n/first-essay", "/p/2", "/n/02", "/p/p/1"} {
		request(path, 404)
	}
	save(&n, "unpublish")
	request("/2", 404)
	request("/n/2", 404)
	save(&n, "publish")
	for _, path := range []string{"/2", "/n/2"} {
		require(t, strings.Contains(request(path, 200), `rel="canonical" href="`+defaults().Base+`/n/2"`), path)
	}
	save(&n, "delete")
	request("/2", 404)
	request("/n/2", 404)
	for i, slug := range []string{"archive", "123"} {
		q := Entry{Kind: "post", Title: slug, Description: "Example", Body: "Body"}
		save(&q, "publish")
		require(t, q.Number == int64(i+3) && q.Path() == "/p/post-"+slug, "reserved slug or number reused")
		request(q.Path(), 200)
	}
}

func TestMonthlyArchive(t *testing.T) {
	a := testApp(t)
	h := a.routes("")
	page := func(url string, status int) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		require(t, w.Code == status, url, w.Code, w.Body.String())
		return w.Body.String()
	}
	for i := 0; i < 24; i++ {
		e := Entry{Kind: "note", Body: "Archive example"}
		action := "publish"
		if i == 23 {
			action = "draft"
		}
		check(a.save(&e, action, nil, defaults()))
	}
	month := time.Now().In(timeZoneForArchiveTest(t)).Format("2006/01")
	index := page("/archive", 200)
	require(t, strings.Contains(index, `aria-expanded="false"`) && strings.Contains(index, "<small>23</small>") && !strings.Contains(index, "Archive example"), "archive must start closed")
	for _, suffix := range []string{"", "?partial=1"} {
		b := page("/archive/"+month+suffix, 200)
		require(t, strings.Count(b, `class="entry"`) == 23 && !strings.Contains(b, `class="next"`), "month incomplete")
	}
	page("/archive/2001/13", 404)
	page("/archive/2001/01", 404)
}
func timeZoneForArchiveTest(t *testing.T) *time.Location {
	loc, err := time.LoadLocation(defaults().Zone)
	check(err)
	return loc
}

func TestPublishedTags(t *testing.T) {
	a := testApp(t)
	h := a.routes("")
	page := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/tags", nil))
		require(t, w.Code == 200, w.Code)
		return w.Body.String()
	}
	require(t, strings.Contains(page(), "No tags yet."), "missing empty state")
	for _, e := range []Entry{{Kind: "note", Body: "First", Tags: "art, test"}, {Kind: "post", Title: "Second", Body: "More", Description: "post", Tags: "art, 2026"}, {Kind: "note", Body: "Draft", Tags: "secret, art"}} {
		action := "publish"
		if e.Body == "Draft" {
			action = "draft"
		}
		check(a.save(&e, action, nil, defaults()))
	}
	b := page()
	require(t, strings.Contains(b, "Art</span><small>2</small>") && !strings.Contains(b, "/tags/secret") && strings.Contains(b, `class="tag-editorial"`) && strings.Contains(b, `href="/tags/2026"`) && !strings.Contains(b, `id="tag-view"`), "wrong public tags")
	_, counts := a.tagList(false)
	require(t, counts["secret"] == 1 && counts["art"] == 3, "admin tags missing")
}

func TestRelatedPosts(t *testing.T) {
	a := testApp(t)
	h := a.routes("")
	page := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require(t, w.Code == 200, path, w.Code)
		return w.Body.String()
	}
	save := func(kind, title, tags, action string) Entry {
		e := Entry{Kind: kind, Title: title, Tags: tags, Description: "Summary", Body: "Text"}
		check(a.save(&e, action, nil, defaults()))
		return e
	}
	current := save("post", "Current", "art, music", "publish")
	save("post", "Unrelated", "artist", "publish")
	save("post", "Draft", "music, art", "draft")
	note := save("note", "", "art, music", "publish")
	for _, path := range []string{current.Path(), note.Path(), "/blog"} {
		require(t, !strings.Contains(page(path), "You might also like"), path)
	}

	save("post", "Best match", "music, art", "publish")
	for _, title := range []string{"First", "Second", "Third", "Fourth", "Fifth"} {
		save("post", title, "art", "publish")
	}
	html := page(current.Path())
	_, afterTags, ok := strings.Cut(html, "#music</a>")
	require(t, ok && strings.Contains(afterTags, "<hr>"), "missing divider after tags")
	_, related, ok := strings.Cut(afterTags, "You might also like")
	require(t, ok, "missing related posts")
	list, _, _ := strings.Cut(related, "</ul>")
	require(t, strings.Count(list, "<li>") == 5, list)
	for _, title := range []string{"Best match", "Fifth", "Fourth", "Third", "Second"} {
		_, list, ok = strings.Cut(list, `<li><a href="/p/`+slug(title)+`">`+title+`</a></li>`)
		require(t, ok, title, related)
	}
}
