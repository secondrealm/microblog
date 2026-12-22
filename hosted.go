package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"
)

// Each hosted request runs in a separate process. Keep sessions in the
// same SQLite snapshot as the content so they survive instance changes.
type hostedStore struct {
	db    *sql.DB
	dirty bool
}

func (s *hostedStore) Delete(token string) error {
	s.dirty = true
	_, err := s.db.Exec("DELETE FROM hosted_sessions WHERE token=?", token)
	return err
}
func (s *hostedStore) Find(token string) ([]byte, bool, error) {
	var b []byte
	err := s.db.QueryRow("SELECT value FROM hosted_sessions WHERE token=? AND expires>?", token, time.Now().Unix()).Scan(&b)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	return b, err == nil, err
}
func (s *hostedStore) Commit(token string, b []byte, expiry time.Time) error {
	s.dirty = true
	if _, err := s.db.Exec("DELETE FROM hosted_sessions WHERE expires<=?", time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.Exec("INSERT OR REPLACE INTO hosted_sessions VALUES(?,?,?)", token, b, expiry.Unix())
	return err
}
func serveRequest(a *App) {
	var in struct {
		Method, Path, Base, Cookie, Type, IP string
		Body                                 []byte
	}
	check(json.NewDecoder(os.Stdin).Decode(&in))
	if !validBase(in.Base) || !strings.HasPrefix(in.Path, "/") {
		panic("invalid hosted request")
	}
	_, err := a.db.Exec("CREATE TABLE IF NOT EXISTS hosted_sessions(token TEXT PRIMARY KEY,value BLOB,expires INTEGER)")
	check(err)
	store := &hostedStore{db: a.db}
	a.sessions.Store = store
	a.limits.hosted = func(ip string) bool {
		_, err := a.db.Exec("CREATE TABLE IF NOT EXISTS hosted_limits(ip TEXT PRIMARY KEY,n INTEGER,expires INTEGER)")
		check(err)
		now := time.Now().Unix()
		_, err = a.db.Exec("DELETE FROM hosted_limits WHERE expires<=?", now)
		check(err)
		var n int
		err = a.db.QueryRow("INSERT INTO hosted_limits VALUES(?,1,?) ON CONFLICT(ip) DO UPDATE SET n=n+1 RETURNING n", ip, now+300).Scan(&n)
		check(err)
		store.dirty = true
		return n <= 6
	}
	a.token = os.Getenv("MICROBLOG_SETUP_TOKEN")
	if len(a.token) >= 32 {
		a.expires = time.Now().Add(time.Minute)
	}
	r := httptest.NewRequest(in.Method, in.Base+in.Path, bytes.NewReader(in.Body))
	r.Header.Set("Cookie", in.Cookie)
	r.Header.Set("Content-Type", in.Type)
	r.RemoteAddr = net.JoinHostPort(in.IP, "443")
	w := httptest.NewRecorder()
	a.routes(in.Base).ServeHTTP(w, r)
	check(a.db.Close())
	check(json.NewEncoder(os.Stdout).Encode(struct {
		Status  int
		Headers http.Header
		Body    []byte
		Save    bool
	}{w.Code, w.Header(), w.Body.Bytes(), store.dirty || in.Method == "POST" && w.Code < 400}))
}
