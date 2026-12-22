package main

import (
	"encoding/json"
	"net/http"
	"time"
)

type archiveMonth struct {
	Year, Label, Key string
	Count            int
}

// Count timestamps in the site's time zone without loading article bodies.
func (a *App) archiveIndex(loc *time.Location) []archiveMonth {
	rows, err := a.db.Query("SELECT stamp FROM entries WHERE published=1 ORDER BY stamp DESC")
	check(err)
	defer rows.Close()
	var months []archiveMonth
	for rows.Next() {
		var stamp int64
		check(rows.Scan(&stamp))
		t := time.UnixMicro(stamp).In(loc)
		key := t.Format("2006-01")
		if len(months) == 0 || months[len(months)-1].Key != key {
			months = append(months, archiveMonth{Year: t.Format("2006"), Label: t.Format("January 2006"), Key: key})
		}
		months[len(months)-1].Count++
	}
	check(rows.Err())
	return months
}

func (a *App) archive(w http.ResponseWriter, r *http.Request, p Page, month string) bool {
	loc, err := time.LoadLocation(p.S.Zone)
	if err != nil {
		loc = time.UTC
	}
	p.Mode = "archive"
	p.Title = "Writing - Archive"
	if month != "" {
		start, err := time.ParseInLocation("2006/01", month, loc)
		if err != nil {
			return false
		}
		p.OpenMonth = start.Format("2006-01")
		p.Title = start.Format("January 2006") + " · Archive"
		rows, err := a.db.Query("SELECT content FROM entries WHERE published=1 AND stamp>=? AND stamp<? ORDER BY stamp DESC,id DESC", start.UnixMicro(), start.AddDate(0, 1, 0).UnixMicro())
		check(err)
		defer rows.Close()
		for rows.Next() {
			var raw string
			var e Entry
			check(rows.Scan(&raw))
			check(json.Unmarshal([]byte(raw), &e))
			p.Cards = append(p.Cards, card(e, p.S.Limit))
		}
		check(rows.Err())
		if len(p.Cards) == 0 {
			return false
		}
		if r.URL.Query().Get("partial") == "1" {
			render(w, "batch", p, 200)
			return true
		}
	}
	p.Months = a.archiveIndex(loc)
	render(w, "layout", p, 200)
	return true
}
