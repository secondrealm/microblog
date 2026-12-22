package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicMetadata(t *testing.T) {
	p := Page{S: defaults(), Mode: "detail", Title: "Test", E: Entry{Kind: "note", Number: 12, Published: 1704067200000000, Modified: 123}}
	p.Canonical = p.S.Base + "/n/12"
	p.S.Base = "https://blog.example.org"
	p.S.Logo = "logo.png"
	p.Canonical = p.S.Base + "/n/12"
	w := httptest.NewRecorder()
	render(w, "layout", p, 200)
	for _, want := range []string{`rel="canonical" href="https://blog.example.org/n/12"`, `property="og:image" content="https://blog.example.org/media/logo.png"`, `name="twitter:card" content="summary"`, `property="article:published_time" content="2024-01-01T00:00:00Z"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Error(want)
		}
	}
}

func TestShareDescription(t *testing.T) {
	if got := viewsExcerpt("First **thought**"); got != "First thought" {
		t.Error(got)
	}
	text := strings.Repeat("word ", 35) + "unfinished"
	if got := viewsExcerpt(text); got != strings.TrimSpace(strings.Repeat("word ", 35))+"…" {
		t.Error(got)
	}
}
