package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/alexedwards/scs/v2"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed static templates migrations
var files embed.FS

type App struct {
	previewSlot                        chan struct{}
	previewTransport                   http.RoundTripper
	db                                 *sql.DB
	dir, token, bufferURL, key, secret string
	authSlots                          chan struct{}
	expires                            time.Time
	sessions                           *scs.SessionManager
	limits                             throttle
}
type Link struct {
	Label, URL, Icon string
	Visible          bool
}
type Settings struct {
	Name, Bio, Base, Zone, Logo, Favicon, Theme, Font, Light, Dark, CSS string
	Links                                                               []Link
	Limit                                                               int
	RSS                                                                 bool
	X, Substack, Webhook                                                string
}

func defaults() Settings {
	return Settings{Name: "Microblog", Base: "http://localhost:8080", Zone: "UTC", Limit: 420, RSS: true, Theme: "system", Light: "#000000", Dark: "#ffffff", Font: "Roboto"}
}
func (a *App) settings() (Settings, string, error) {
	s := defaults()
	var raw, pw string
	err := a.db.QueryRow("SELECT config,password FROM settings").Scan(&raw, &pw)
	if err == sql.ErrNoRows {
		return s, "", nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	}
	return s, pw, err
}
func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func check(err error) {
	if err != nil {
		panic(err)
	}
}
func copyTree(src, dst string) error {
	absoluteSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	absoluteDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if strings.HasPrefix(absoluteDst+"/", absoluteSrc+"/") {
		return errors.New("destination inside source")
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." || rel == "setup-token" || rel == ".lock" || strings.HasSuffix(rel, ".db-shm") {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlinks not supported")
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}
func lock(dir string) *os.File {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(err)
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		panic("stop the running instance first")
	}
	return f
}
func openApp(dir string) *App {
	check(os.MkdirAll(filepath.Join(dir, "uploads"), 0700))
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, "blog.db")}
	dsn := u.String() + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	check(err)
	db.SetMaxOpenConns(1)
	goose.SetBaseFS(files)
	check(goose.SetDialect("sqlite3"))
	version, err := goose.GetDBVersion(db)
	check(err)
	migrations, err := goose.CollectMigrations("migrations", 0, goose.MaxVersion)
	check(err)
	if version > migrations[len(migrations)-1].Version {
		panic("database is newer than this executable")
	}
	if version > 0 && version < migrations[len(migrations)-1].Version {
		check(db.Close())
		check(copyTree(dir, dir+".before-"+time.Now().UTC().Format("20060102150405")))
		db, err = sql.Open("sqlite", dsn)
		check(err)
		db.SetMaxOpenConns(1)
	}
	check(goose.Up(db, "migrations"))
	_, err = db.Exec("UPDATE jobs SET status='needs review' WHERE status='sending'")
	check(err)
	sm := scs.New()
	sm.Cookie.Name = "microblog"
	sm.Cookie.SameSite = http.SameSiteStrictMode
	sm.Cookie.Persist = false
	sm.Lifetime = 12 * time.Hour
	return &App{previewSlot: make(chan struct{}, 1), previewTransport: previewTransport, authSlots: make(chan struct{}, 2), db: db, dir: dir, sessions: sm, bufferURL: "https://api.buffer.com", key: os.Getenv("BUFFER_TOKEN"), secret: os.Getenv("WEBHOOK_SECRET")}
}
func main() {
	defer func() {
		if e := recover(); e != nil {
			slog.Error("microblog stopped", "reason", e)
			os.Exit(1)
		}
	}()
	syscall.Umask(0077)
	path := flag.String("data", "data", "persistent directory")
	flag.Parse()
	dir, err := filepath.Abs(*path)
	check(err)
	cmd := flag.Arg(0)
	if cmd == "restore" || cmd == "backup" {
		other, err := filepath.Abs(flag.Arg(1))
		check(err)
		if flag.Arg(1) == "" || strings.HasPrefix(other+"/", dir+"/") || strings.HasPrefix(dir+"/", other+"/") {
			panic("supply a separate new destination or backup source")
		}
		if cmd == "restore" {
			dir, other = other, dir
		}
		_, err = os.Stat(filepath.Join(dir, "blog.db"))
		check(err)
		defer lock(dir).Close()
		check(copyTree(dir, other))
		return
	}
	check(os.MkdirAll(dir, 0700))
	defer lock(dir).Close()
	a := openApp(dir)
	defer a.db.Close()
	s, pw, err := a.settings()
	check(err)
	switch cmd {
	case "request":
		serveRequest(a)
		return
	case "export":
		check(a.export(flag.Arg(1)))
		return
	case "password":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 1025))
		check(err)
		password := strings.TrimRight(string(b), "\r\n")
		if pw == "" || len(password) < 12 || len(password) > 1024 {
			panic("initialized site and 12–1024 byte password on stdin required")
		}
		_, err = a.db.Exec("UPDATE settings SET password=?", hash(password))
		check(err)
		return
	case "", "serve":
	default:
		panic("expected serve, backup, restore, export or password")
	}
	cfg := struct{ Bind, Base string }{Bind: "127.0.0.1:8080"}
	if b, e := os.ReadFile(filepath.Join(dir, "config.json")); e == nil {
		check(json.Unmarshal(b, &cfg))
	} else if !os.IsNotExist(e) {
		check(e)
	}
	if v := os.Getenv("MICROBLOG_BIND"); v != "" {
		cfg.Bind = v
	}
	if v := os.Getenv("MICROBLOG_BASE"); v != "" {
		cfg.Base = v
	}
	if cfg.Base != "" {
		s.Base = strings.TrimSuffix(cfg.Base, "/")
	}
	if !validBase(s.Base) {
		panic("invalid site URL")
	}
	a.sessions.Cookie.Secure = strings.HasPrefix(s.Base, "https://")
	if pw == "" {
		a.token = random()
		a.expires = time.Now().Add(30 * time.Minute)
		tokenPath := filepath.Join(dir, "setup-token")
		check(os.WriteFile(tokenPath, []byte(a.token+"\n"), 0600))
		check(os.Chmod(tokenPath, 0600))
		defer os.Remove(tokenPath)
		fmt.Printf("Open %s/admin/setup\nRead the one-time token (valid 30 minutes) from %s\n", s.Base, tokenPath)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := http.Server{Addr: cfg.Bind, Handler: a.routes(cfg.Base), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 35 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	go func() { defer close(done); a.worker(ctx) }()
	errs := make(chan error, 1)
	go func() { errs <- server.ListenAndServe() }()
	slog.Info("listening", "address", cfg.Bind)
	select {
	case err := <-errs:
		check(err)
	case <-ctx.Done():
	}
	timeout, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	check(server.Shutdown(timeout))
	<-done
}
