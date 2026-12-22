package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBackdatedEntry(t *testing.T) {
	for _, kind := range []string{"note", "post"} {
		t.Run(kind, func(t *testing.T) {
			a := testApp(t)
			s := defaults()
			s.Zone = "America/New_York"
			s.Webhook = "https://example.org"
			e := Entry{Kind: kind, Title: "Dated post", Description: "A description", Body: "Backdated entry", PublishDate: "2020-03-08"}
			check(a.save(&e, "draft", nil, s))
			e, err := get(a.db, "id=?", e.ID)
			check(err)
			require(t, e.PublishDate == "2020-03-08" && e.Published == 0 && !e.Live, "draft must retain the selected day privately")
			check(a.save(&e, "publish", []string{"webhook"}, s))
			path, created := e.Path(), e.Created
			require(t, e.Published == time.Date(2020, 3, 8, 16, 0, 0, 0, time.UTC).UnixMicro() && e.PublishDate == "", "daylight saving date")
			require(t, len(a.jobs()) == 1, "first publish should honor the requested destination")
			check(a.save(&Entry{Kind: "note", Body: "Older", PublishDate: "2020-01-15"}, "publish", nil, s))
			e.PublishDate = "2019-12-31"
			check(a.save(&e, "update", []string{"webhook"}, s))
			require(t, e.Path() == path && e.Created == created && len(a.jobs()) == 1, "update changed permalink, creation time or deliveries")
			loc, err := time.LoadLocation(s.Zone)
			check(err)
			months := a.archiveIndex(loc)
			require(t, len(months) == 2 && months[0].Key == "2020-01" && months[1].Key == "2019-12", "archive order")
			entries, _ := a.list("", "", "", "", "published", 10)
			require(t, len(entries) == 2 && entries[1].ID == e.ID && entries[1].Published == e.Published, "feed order")
			rss := httptest.NewRecorder()
			a.feeds(rss, "/feed.xml", s)
			require(t, strings.Contains(rss.Body.String(), "31 Dec 2019"), "RSS date")
			stamp := e.Published
			check(a.save(&e, "unpublish", nil, s))
			check(a.save(&e, "publish", nil, s))
			require(t, stamp == e.Published && e.Path() == path && len(a.jobs()) == 1, "republish changed date, URL or jobs")
		})
	}
}

func TestPublicationDateValidation(t *testing.T) {
	now := time.Date(2026, 1, 2, 2, 30, 45, 123000, time.UTC)
	zone := "America/New_York"
	for _, date := range []string{"2026-01-02", "2025-02-29", "yesterday", "0000-12-01"} {
		e := Entry{Live: true, PublishDate: date}
		require(t, e.applyPublishDate(now, zone) == errPublishDate, "unexpectedly accepted", date)
	}
	for _, date := range []string{"", "2026-01-01"} {
		e := Entry{Live: true, PublishDate: date}
		check(e.applyPublishDate(now, zone))
		require(t, e.Published == now.UnixMicro(), "current timestamp lost")
		e.PublishDate = "2026-01-01"
		check(e.applyPublishDate(now.AddDate(0, 1, 0), zone))
		require(t, e.Published == now.UnixMicro(), "ordinary edit changed timestamp")
	}
}
