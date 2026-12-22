package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

type Job struct {
	Event, Dest, Status string
	Attempts            int
	Entry               int64
}
type Payload struct {
	Event string `json:"event_id"`
	URL   string `json:"url"`
	Type  string `json:"type"`
	Text  string `json:"text"`
}
type queued struct {
	Payload
	Address string
}

// Buffer's X destination uses the standard 280-unit allowance. Keep links
// intact when shortening and count them at their shortened length.
var socialURL = regexp.MustCompile(`(?i)https?://[^[:space:]]+`)

func xUnits(cluster string) int {
	first, _ := utf8.DecodeRuneInString(cluster)
	if first >= 0x1f000 || strings.ContainsAny(cluster, "\ufe0f\u20e3") {
		return 2
	}
	n := 0
	for _, r := range cluster {
		switch {
		case r <= 0x10ff, r >= 0x2000 && r <= 0x200d, r >= 0x2010 && r <= 0x201f, r >= 0x2032 && r <= 0x2037:
			n++
		default:
			n += 2
		}
	}
	return n
}

// fitSocial returns the longest prefix within budget, without splitting a grapheme.
func fitSocial(text, dest string, budget int) string {
	remaining := text
	for len(remaining) > 0 {
		pos := socialURL.FindStringIndex(remaining)
		end := len(remaining)
		if pos != nil {
			end = pos[0]
		}
		g := uniseg.NewGraphemes(remaining[:end])
		for g.Next() {
			units := utf8.RuneCountInString(g.Str())
			if dest == "x" {
				units = xUnits(g.Str())
			}
			if units > budget {
				return text[:len(text)-len(remaining)]
			}
			budget -= units
			remaining = remaining[len(g.Str()):]
		}
		if pos == nil {
			break
		}
		size := pos[1] - pos[0]
		units := utf8.RuneCountInString(remaining[:size])
		if dest == "x" {
			units = 23
		}
		if units > budget {
			return text[:len(text)-len(remaining)]
		}
		remaining = remaining[size:]
		budget -= units
	}
	return text
}

func socialText(e Entry, dest, link string) string {
	text := e.Social
	if text == "" {
		text = e.Description
		if e.Kind == "note" {
			text = plain(markdown(e.Body))
		}
	}
	if dest == "webhook" {
		return text
	}
	limit, linkUnits := 10000, utf8.RuneCountInString(link)
	if dest == "x" {
		limit, linkUnits = 280, 23
	}
	if e.Kind == "note" && text != "" && fitSocial(text, dest, limit) == text {
		return text
	}
	budget := limit - linkUnits - 1
	if fitSocial(text, dest, budget) != text {
		text = strings.TrimSpace(fitSocial(text, dest, budget-1)) + "…"
	}
	return strings.TrimSpace(text + " " + link)
}
func destination(s Settings, dest string) string {
	switch dest {
	case "webhook":
		return s.Webhook
	case "x":
		return s.X
	case "substack":
		return s.Substack
	}
	return ""
}
func (a *App) enqueue(tx *sql.Tx, e Entry, dests []string, s Settings) error {
	for _, d := range dests {
		addr := destination(s, d)
		if addr == "" {
			continue
		}
		link := s.Base + e.Path()
		payload := queued{Payload: Payload{Event: random(), URL: link, Type: e.Kind, Text: socialText(e, d, link)}, Address: addr}
		_, err := tx.Exec("INSERT INTO jobs(event,entry,dest,payload,status) VALUES(?,?,?,?,'pending') ON CONFLICT(entry,dest) DO NOTHING", payload.Event, e.ID, d, encode(payload))
		if err != nil {
			return err
		}
	}
	return nil
}
func (a *App) jobs() []Job {
	rows, err := a.db.Query("SELECT event,dest,status,attempts,entry FROM jobs ORDER BY rowid DESC LIMIT 100")
	check(err)
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		check(rows.Scan(&j.Event, &j.Dest, &j.Status, &j.Attempts, &j.Entry))
		out = append(out, j)
	}
	check(rows.Err())
	return out
}

const mutation = `mutation Publish($input: CreatePostInput!) {
 createPost(input: $input) {
 ... on PostActionSuccess { post { id } }
 ... on MutationError { message }
 }
}`

func (a *App) deliver(ctx context.Context, d string, p queued) string {
	s, _, err := a.settings()
	if err != nil || destination(s, d) != p.Address || p.Address == "" {
		return "failed"
	}
	body := encode(p.Payload)
	endpoint := p.Address
	if d != "webhook" {
		if a.key == "" || p.Text == "" {
			return "failed"
		}
		endpoint = a.bufferURL
		body = encode(map[string]any{"query": mutation, "variables": map[string]any{"input": map[string]any{"channelId": p.Address, "text": p.Text, "mode": "shareNow", "schedulingType": "automatic"}}})
	} else if a.secret == "" {
		return "failed"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(body))
	if err != nil {
		return "failed"
	}
	req.Header.Set("Content-Type", "application/json")
	if d == "webhook" {
		mac := hmac.New(sha256.New, []byte(a.secret))
		mac.Write([]byte(body))
		req.Header.Set("X-Microblog-Signature", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		req.Header.Set("Idempotency-Key", p.Event)
	} else {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "needs review"
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || d == "webhook" && resp.StatusCode >= 500 {
		return "pending"
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 408 {
		return "needs review"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "failed"
	}
	if d == "webhook" {
		return "sent"
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(b) > 65536 {
		return "needs review"
	}
	var result struct {
		Data struct {
			CreatePost struct {
				Post    struct{ ID string }
				Message string
			}
		}
		Errors []json.RawMessage
	}
	if json.Unmarshal(b, &result) != nil {
		return "needs review"
	}
	if result.Data.CreatePost.Post.ID != "" {
		return "sent"
	}
	if result.Data.CreatePost.Message != "" || len(result.Errors) > 0 {
		return "failed"
	}
	return "needs review"
}
func (a *App) process(ctx context.Context) error {
	var d, raw, event string
	var attempts int
	// A crash after claiming a job leaves its delivery uncertain. Never replay it automatically.
	err := a.db.QueryRow(`UPDATE jobs SET status='sending',attempts=attempts+1 WHERE event=(
 SELECT event FROM jobs JOIN entries ON entry=id WHERE status='pending' AND published=1 AND due<=? ORDER BY due,jobs.rowid LIMIT 1)
 RETURNING event,dest,payload,attempts`, time.Now().Unix()).Scan(&event, &d, &raw, &attempts)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var p queued
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return err
	}
	status := a.deliver(ctx, d, p)
	if status == "pending" && attempts >= 5 {
		status = "failed"
	}
	_, err = a.db.Exec("UPDATE jobs SET status=?,due=? WHERE event=?", status, time.Now().Unix()+(15<<attempts), event)
	return err
}
func (a *App) worker(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.process(ctx); err != nil {
				slog.Error("delivery queue unavailable")
			}
		}
	}
}
