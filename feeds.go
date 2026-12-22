package main

import (
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type rssItem struct {
	Title string `xml:"title,omitempty"`
	Link  string `xml:"link"`
	GUID  string `xml:"guid"`
	Date  string `xml:"pubDate"`
	Body  string `xml:"description"`
}
type rssFeed struct {
	XMLName     xml.Name  `xml:"rss"`
	Version     string    `xml:"version,attr"`
	Title       string    `xml:"channel>title"`
	Link        string    `xml:"channel>link"`
	Description string    `xml:"channel>description"`
	Items       []rssItem `xml:"channel>item"`
}

func absolute(raw template.HTML, base string) string {
	u, err := url.Parse(base)
	check(err)
	var b strings.Builder
	for _, n := range nodes(raw) {
		walk(n, func(c *html.Node) {
			for i, attr := range c.Attr {
				if attr.Key == "src" || attr.Key == "href" {
					if v, err := u.Parse(attr.Val); err == nil {
						c.Attr[i].Val = v.String()
					}
				}
			}
		})
		check(html.Render(&b, n))
	}
	return b.String()
}
func (a *App) feeds(w http.ResponseWriter, path string, s Settings) {
	if path == "/robots.txt" {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "User-agent: *\nDisallow: /admin\nSitemap: %s/sitemap.xml\n", s.Base)
		return
	}
	if path == "/sitemap.xml" {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, xml.Header, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
		emit := func(path string) {
			fmt.Fprint(w, "<url><loc>")
			check(xml.EscapeText(w, []byte(s.Base+path)))
			fmt.Fprint(w, "</loc></url>")
		}
		for _, path := range []string{"/blog", "/notes", "/posts", "/archive", "/tags"} {
			emit(path)
		}
		rows, err := a.db.Query("SELECT kind,slug,json_extract(content,'$.Number') FROM entries WHERE published=1")
		check(err)
		defer rows.Close()
		for rows.Next() {
			var e Entry
			check(rows.Scan(&e.Kind, &e.Slug, &e.Number))
			emit(e.Path())
		}
		check(rows.Err())
		fmt.Fprint(w, "</urlset>")
		return
	}
	kind := ""
	if path == "/posts/feed.xml" {
		kind = "post"
	} else if path == "/notes/feed.xml" {
		kind = "note"
	}
	entries, _ := a.list(kind, "", "", "", "", 50)
	rss := rssFeed{Version: "2.0", Title: s.Name, Link: s.Base + "/blog", Description: s.Bio}
	if rss.Description == "" {
		rss.Description = s.Name
	}
	items := []map[string]any{}
	for _, e := range entries {
		link := s.Base + e.Path()
		body := absolute(markdown(e.Body), link)
		date := time.UnixMicro(e.Published).UTC()
		rss.Items = append(rss.Items, rssItem{e.Title, link, link, date.Format(time.RFC1123Z), body})
		item := map[string]any{"id": link, "url": link, "content_html": body, "date_published": date, "date_modified": time.UnixMicro(e.Modified).UTC(), "tags": e.Labels()}
		if e.Title != "" {
			item["title"] = e.Title
		}
		items = append(items, item)
	}
	if path == "/feed.json" {
		w.Header().Set("Content-Type", "application/feed+json")
		fmt.Fprint(w, encode(map[string]any{"version": "https://jsonfeed.org/version/1.1", "title": s.Name, "home_page_url": rss.Link, "feed_url": s.Base + path, "items": items}))
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml")
	fmt.Fprint(w, xml.Header)
	check(xml.NewEncoder(w).Encode(rss))
}
