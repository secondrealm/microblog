package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type Entry struct {
	// A draft can remember a calendar day without becoming published.
	PublishDate                                        string       `json:",omitempty"`
	Preview                                            *LinkPreview `json:",omitempty"`
	HiddenURL                                          string       `json:",omitempty"`
	ID, Number                                         int64
	Kind, Slug, Title, Body, Description, Social, Tags string
	Destinations                                       string
	Created, Modified, Published                       int64
	Live                                               bool
}

func (e Entry) Selected(d string) bool { return strings.Contains(","+e.Destinations+",", ","+d+",") }
func (e Entry) Path() string {
	if e.Kind == "note" {
		return "/n/" + strconv.FormatInt(e.Number, 10)
	}
	return "/p/" + e.Slug
}
func (e Entry) Type() string {
	if e.Kind == "post" {
		return "Post"
	}
	return "Note"
}
func (e Entry) Date(zone string) string {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	return time.UnixMicro(e.Published).In(loc).Format("January 2, 2006")
}
func (e Entry) Month(zone string) string {
	loc, _ := time.LoadLocation(zone)
	return time.UnixMicro(e.Published).In(loc).Format("January 2006")
}
func (e Entry) Labels() []string {
	if e.Tags == "" {
		return nil
	}
	return strings.Split(e.Tags, ", ")
}

var whitespace = regexp.MustCompile(`[ \t\r\n\f]+`)
var invalid = regexp.MustCompile("[^a-z0-9]+")

var numericSlug = regexp.MustCompile("^[0-9]+$")

func reservedSlug(s string) bool {
	switch s {
	case "admin", "media", "static", "api", "health", "blog", "posts", "notes", "search", "archive", "tags", "n", "p":
		return true
	}
	return numericSlug.MatchString(s)
}

func slug(v string) string {
	v = invalid.ReplaceAllString(strings.ToLower(v), "-")
	return strings.Trim(v[:min(80, len(v))], "-")
}
func tags(s string) string {
	seen := map[string]bool{}
	var out []string
	for _, v := range strings.Split(s, ",") {
		if t := slug(v); t != "" && !seen[t] {
			out = append(out, t)
			seen[t] = true
		}
	}
	return strings.Join(out, ", ")
}

var markdownRenderer = goldmark.New(goldmark.WithExtensions(extension.Linkify))

func markdown(s string) template.HTML {
	var b bytes.Buffer
	check(markdownRenderer.Convert([]byte(s), &b))
	return template.HTML(b.String())
}
func nodes(s template.HTML) []*html.Node {
	n, err := html.ParseFragment(strings.NewReader(string(s)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	check(err)
	return n
}
func walk(n *html.Node, visit func(*html.Node)) {
	visit(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, visit)
	}
}
func plain(s template.HTML) string {
	var b strings.Builder
	for _, n := range nodes(s) {
		walk(n, func(c *html.Node) {
			if c.Type == html.TextNode {
				b.WriteString(c.Data)
			} else if c.Data == "br" {
				b.WriteString("\n")
			}
		})
	}
	return strings.TrimSpace(b.String())
}

type Card struct {
	Entry
	Full, Short template.HTML
}

func card(e Entry, limit int) Card {
	var full template.HTML
	if e.Kind == "post" {
		full = template.HTML(template.HTMLEscapeString(e.Description))
	} else {
		full = markdown(e.Body)
	}
	result := Card{Entry: e, Full: full}
	// Slice text nodes only. Serialize the retained tree to close nested links and formatting.
	tree := nodes(full)
	var joined strings.Builder
	// Collapse browser whitespace outside preformatted blocks before counting.

	lastSpace := true
	for _, n := range tree {
		walk(n, func(c *html.Node) {
			if c.Type == html.TextNode {
				pre := false
				for parent := c.Parent; parent != nil; parent = parent.Parent {
					if parent.DataAtom == atom.Pre {
						pre = true
						break
					}
				}
				if !pre {
					c.Data = whitespace.ReplaceAllString(c.Data, " ")
					if lastSpace {
						c.Data = strings.TrimPrefix(c.Data, " ")
					}
				}
				if c.Data != "" {
					lastSpace = strings.HasSuffix(c.Data, " ")
				}
				joined.WriteString(c.Data)
			}
		})
	}
	text := strings.TrimSpace(joined.String())
	g := uniseg.NewGraphemes(text)
	cut := 0
	for i := 0; i < limit; i++ {
		if !g.Next() {
			return result
		}
		_, cut = g.Positions()
	}
	if !g.Next() {
		return result
	}
	cut += strings.Index(joined.String(), text)
	var trim func(*html.Node)
	trim = func(n *html.Node) {
		if n.Type == html.TextNode {
			n.Data = n.Data[:min(cut, len(n.Data))]
			cut -= len(n.Data)
			if cut == 0 {
				n.Data += "…"
			}
		}
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if cut == 0 {
				n.RemoveChild(c)
			} else {
				trim(c)
			}
			c = next
		}
	}
	var b bytes.Buffer
	for _, n := range tree {
		if cut == 0 {
			break
		}
		trim(n)
		check(html.Render(&b, n))
	}
	result.Short = template.HTML(b.String())
	return result
}

type queryer interface{ QueryRow(string, ...any) *sql.Row }

func get(q queryer, cond string, args ...any) (Entry, error) {
	var e Entry
	var raw string
	err := q.QueryRow("SELECT content FROM entries WHERE "+cond, args...).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &e)
	}
	return e, err
}

func (a *App) relatedPosts(e Entry) []Entry {
	if e.Kind != "post" || e.Tags == "" {
		return nil
	}
	rows, err := a.db.Query(`
		SELECT p.slug, json_extract(p.content, '$.Title')
		FROM entries AS p
		JOIN json_each(?) AS tag
		  ON instr(', ' || json_extract(p.content, '$.Tags') || ', ', ', ' || tag.value || ', ') > 0
		WHERE p.published = 1 AND p.kind = 'post' AND p.id <> ?
		GROUP BY p.id
		ORDER BY count(*) DESC, p.stamp DESC, p.id DESC
		LIMIT 5`, encode(e.Labels()), e.ID)
	check(err)
	defer rows.Close()
	var posts []Entry
	for rows.Next() {
		post := Entry{Kind: "post"}
		check(rows.Scan(&post.Slug, &post.Title))
		posts = append(posts, post)
	}
	check(rows.Err())
	return posts
}

func (a *App) list(kind, tag, search, cursor, status string, size int) ([]Entry, string) {
	sqlText := "SELECT content FROM entries WHERE 1=1"
	var args []any
	if status != "all" {
		sqlText += " AND published=?"
		args = append(args, status != "draft")
	}
	if kind != "" {
		sqlText += " AND kind=?"
		args = append(args, kind)
	}
	if tag != "" {
		sqlText += " AND instr(', '||json_extract(content,'$.Tags')||', ',?)>0"
		args = append(args, ", "+tag+", ")
	}
	if strings.TrimSpace(search) != "" {
		var terms []string
		for _, w := range strings.Fields(search) {
			terms = append(terms, "\""+strings.ReplaceAll(w, "\"", "\"\"")+"\"*")
			if len(terms) == 20 {
				break
			}
		}
		sqlText += " AND id IN (SELECT rowid FROM search WHERE search MATCH ?)"
		args = append(args, strings.Join(terms, " AND "))
	}
	if cursor != "" {
		var stamp, id int64
		if _, err := fmt.Sscanf(cursor, "%d.%d", &stamp, &id); err != nil {
			return nil, ""
		}
		sqlText += " AND (stamp,id)<(?,?)"
		args = append(args, stamp, id)
	}
	rows, err := a.db.Query(sqlText+" ORDER BY stamp DESC,id DESC LIMIT ?", append(args, size+1)...)
	check(err)
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		if len(out) == size {
			e := out[size-1]
			return out, fmt.Sprintf("%d.%d", e.Published, e.ID)
		}
		var raw string
		var e Entry
		check(rows.Scan(&raw))
		check(json.Unmarshal([]byte(raw), &e))
		out = append(out, e)
	}
	check(rows.Err())
	return out, ""
}

var errPublishDate = fmt.Errorf("choose a valid publication date no later than today")

// Published remains the authoritative timestamp. Preserve its exact time on
// ordinary edits, including a round trip through the date-only editor.
func (e *Entry) applyPublishDate(now time.Time, zone string) error {
	if e.PublishDate == "" {
		if e.Live && e.Published == 0 {
			e.Published = now.UnixMicro()
		}
		return nil
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return err
	}
	today := now.In(loc).Format(time.DateOnly)
	day, err := time.Parse(time.DateOnly, e.PublishDate)
	if err != nil || day.Year() < 1 || e.PublishDate > today {
		return errPublishDate
	}
	// Noon avoids daylight-saving transitions around local midnight.
	stamp := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc)
	if stamp.Format(time.DateOnly) != e.PublishDate || stamp.UnixMicro() == 0 {
		return errPublishDate
	}
	if !e.Live {
		return nil
	}
	if e.Published == 0 || time.UnixMicro(e.Published).In(loc).Format(time.DateOnly) != e.PublishDate {
		if e.PublishDate == today {
			stamp = now
		}
		e.Published = stamp.UnixMicro()
	}
	e.PublishDate = ""
	return nil
}

func (a *App) save(e *Entry, action string, dests []string, s Settings) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().UnixMicro()
	if e.ID != 0 {
		old, err := get(tx, "id=?", e.ID)
		if err != nil {
			return fmt.Errorf("entry unavailable")
		}
		if e.Modified != old.Modified {
			return fmt.Errorf("entry changed, reload before saving")
		}
		if action == "delete" {
			_, err = tx.Exec("DELETE FROM search WHERE rowid=?", e.ID)
			if err != nil {
				return err
			}
			_, err = tx.Exec("DELETE FROM entries WHERE id=?", e.ID)
			if err != nil {
				return err
			}
			return tx.Commit()
		}

		e.Number = old.Number
		e.Kind, e.Created, e.Published, e.Live = old.Kind, old.Created, old.Published, old.Live
		if old.Published != 0 {
			e.Destinations = old.Destinations
			e.Slug = old.Slug
		}
		if old.Live && action != "update" && action != "unpublish" {
			return fmt.Errorf("published content requires explicit update")
		}
		if !old.Live && (action == "update" || action == "unpublish") {
			return fmt.Errorf("draft requires explicit publish")
		}
		if action == "unpublish" {
			*e = old
			e.Live = false
			_, err = tx.Exec("UPDATE jobs SET status='cancelled' WHERE entry=? AND status='pending'", e.ID)
			if err != nil {
				return err
			}
		}
	} else {
		if action != "draft" && action != "publish" {
			return fmt.Errorf("invalid action")
		}
		e.Created = now
		e.Number = 0
	}
	if e.Kind != "post" && e.Kind != "note" {
		return fmt.Errorf("invalid type")
	}
	if e.Kind == "note" {
		e.Title = ""
		e.Description = ""
	}
	if e.Published == 0 {
		e.Destinations = strings.Join(dests, ",")
	}
	first := action == "publish" && e.Published == 0
	if action == "publish" {
		e.Live = true
	}
	if action != "unpublish" {
		if err := e.applyPublishDate(time.UnixMicro(now), s.Zone); err != nil {
			return err
		}
	}
	if e.Live && (strings.TrimSpace(e.Body) == "" || e.Kind == "post" && (strings.TrimSpace(e.Title) == "" || strings.TrimSpace(e.Description) == "")) {
		return fmt.Errorf("body required, posts also need title and description")
	}
	e.Modified = now
	e.Tags = tags(e.Tags)
	base := slug(e.Slug)
	if e.Kind == "note" && e.Number == 0 {
		base = "draft-" + random()[:16]
	}
	if e.Published != 0 && !first {
		base = e.Slug
	}
	if base == "" {
		base = slug(e.Title)
		if base == "" {
			base = slug(plain(markdown(e.Body)))
		}
		if base == "" {
			base = strings.ToLower(random()[:12])
		}
	}
	if e.Kind == "post" && reservedSlug(base) {
		base = "post-" + base
	}
	e.Slug = base
	for i := 2; ; i++ {
		var exists bool
		err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM entries WHERE kind=? AND slug=? AND id<>?)", e.Kind, e.Slug, e.ID).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			break
		}
		e.Slug = base + "-" + strconv.Itoa(i)
	}
	if e.ID == 0 {
		res, err := tx.Exec("INSERT INTO entries VALUES(NULL,?,?,0,0,'{}')", e.Kind, e.Slug)
		if err != nil {
			return err
		}
		e.ID, err = res.LastInsertId()
		if err != nil {
			return err
		}
	}
	if first {
		result, err := tx.Exec("INSERT INTO permalinks(entry) VALUES(?)", e.ID)
		if err != nil {
			return err
		}
		e.Number, err = result.LastInsertId()
		if err != nil {
			return err
		}
		if e.Kind == "note" {
			e.Slug = strconv.FormatInt(e.Number, 10)
		}
	}
	_, err = tx.Exec("UPDATE entries SET slug=?,published=?,stamp=?,content=? WHERE id=?", e.Slug, e.Live, e.Published, encode(e), e.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO search(rowid,title,body,description,tags) VALUES(?,?,?,?,?)", e.ID, e.Title, e.Body, e.Description, e.Tags)
	if err != nil {
		return err
	}
	if first {
		if err = a.enqueue(tx, *e, dests, s); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (a *App) export(dir string) error {
	if dir == "" {
		return fmt.Errorf("provide a new export directory")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	entries, _ := a.list("", "", "", "", "all", 1<<30)
	for _, e := range entries {
		name := filepath.Join(dir, e.Kind+"-"+e.Slug+".md")
		if err := os.WriteFile(name, []byte(e.Body), 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "entries.json"), []byte(encode(entries)), 0600); err != nil {
		return err
	}
	return copyTree(filepath.Join(a.dir, "uploads"), filepath.Join(dir, "media"))
}
func nextURL(u *url.URL, cursor string) string {
	if cursor == "" {
		return ""
	}
	q := u.Query()
	q.Set("cursor", cursor)
	q.Del("partial")
	return u.Path + "?" + q.Encode()
}
