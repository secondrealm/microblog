package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type LinkPreview struct {
	URL, Domain, Title, Description, Image string
}

func previewURL(u *url.URL) bool {
	if u == nil || u.User != nil || u.Opaque != "" || len(u.String()) > 4096 {
		return false
	}
	if !(u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") || u.Scheme == "http" && (u.Port() == "" || u.Port() == "80")) {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return publicAddress(ip)
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".internal") && !strings.Contains(host, "%")
}

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]>>5 != 1 {
		return false
	}
	for _, block := range specialNetworks {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

var errPreview = errors.New("preview unavailable")

// Resolve once per connection and dial only a vetted literal IP, including
// redirects and images. The transport keeps the original hostname for TLS.
func dialPreview(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "80" && port != "443") {
		return nil, errPreview
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, errPreview
	}
	for _, ip := range ips {
		if !publicAddress(ip) {
			return nil, errPreview
		}
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errPreview
}

var previewTransport = &http.Transport{DialContext: dialPreview, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10, TLSHandshakeTimeout: 3 * time.Second}

func previewClient(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || !previewURL(req.URL) {
			return errPreview
		}
		req.Header.Del("Referer")
		return nil
	}}
}

func firstLink(e Entry) string {
	for _, source := range []string{e.Body, e.Description} {
		if !strings.Contains(source, "://") && !strings.Contains(source, "www.") {
			continue
		}
		var target string
		for _, n := range nodes(markdown(source)) {
			walk(n, func(c *html.Node) {
				if target != "" || c.DataAtom != atom.A {
					return
				}
				for _, attr := range c.Attr {
					if attr.Key == "href" {
						u, err := url.Parse(attr.Val)
						if err == nil && previewURL(u) {
							target = u.String()
						}
					}
				}
			})
			if target != "" {
				return target
			}
		}
	}
	return ""
}

func fetchPreviewPart(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil || !previewURL(req.URL) {
		return nil, nil, errPreview
	}
	req.Header.Set("User-Agent", "Microblog-LinkPreview/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, errPreview
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, errPreview
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return b, resp.Request.URL, err
}
func compactText(v string, n int) string {
	r := []rune(strings.Join(strings.Fields(v), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
func metadata(data []byte, base *url.URL) (*LinkPreview, string) {
	z := html.NewTokenizer(bytes.NewReader(data))
	fields := map[string]string{}
scanning:
	for {
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			break scanning
		case html.StartTagToken, html.SelfClosingTagToken:
			token := z.Token()
			switch token.DataAtom {
			case atom.Body:
				break scanning
			case atom.Title:
				if z.Next() == html.TextToken {
					fields["title"] = string(z.Text())
				}
			case atom.Meta:
				var key, value string
				for _, a := range token.Attr {
					switch a.Key {
					case "name", "property":
						key = strings.ToLower(strings.TrimSpace(a.Val))
					case "content":
						value = strings.TrimSpace(a.Val)
					}
				}
				if fields[key] == "" {
					fields[key] = value
				}
			}
		case html.EndTagToken:
			if z.Token().DataAtom == atom.Head {
				break scanning
			}
		}
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if fields[k] != "" {
				return fields[k]
			}
		}
		return ""
	}
	title := compactText(pick("og:title", "twitter:title", "title"), 140)
	desc := compactText(pick("og:description", "twitter:description", "description"), 240)
	raw := pick("og:image:secure_url", "og:image", "og:image:url", "twitter:image", "twitter:image:src")
	if title == "" && desc == "" && raw == "" {
		return nil, ""
	}
	if title == "" {
		title = base.Hostname()
	}
	preview := &LinkPreview{Title: title, Description: desc}
	if raw != "" {
		if target, err := base.Parse(raw); err == nil && previewURL(target) {
			return preview, target.String()
		}
	}
	return preview, ""
}

func (a *App) thumbnail(data []byte) string {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 10000 || cfg.Height > 10000 || cfg.Width*cfg.Height > 12000000 {
		return ""
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	width, height := min(cfg.Width, 640), min(cfg.Height, 640)
	if cfg.Width > cfg.Height {
		height = max(1, width*cfg.Height/cfg.Width)
	} else {
		width = max(1, height*cfg.Width/cfg.Height)
	}
	thumb := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			thumb.Set(x, y, src.At(x*cfg.Width/width, y*cfg.Height/height))
		}
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 86}) != nil {
		return ""
	}
	name := fmt.Sprintf("%x.jpg", sha256.Sum256(buf.Bytes()))
	if os.WriteFile(filepath.Join(a.dir, "uploads", name), buf.Bytes(), 0600) != nil {
		return ""
	}
	return name
}

func (a *App) fetchCard(ctx context.Context, raw string) *LinkPreview {
	client := previewClient(a.previewTransport)
	data, base, err := fetchPreviewPart(ctx, client, raw, 512<<10)
	if err != nil || !strings.Contains(http.DetectContentType(data), "text/html") {
		return nil
	}
	card, img := metadata(data, base)
	if card == nil {
		return nil
	}
	card.URL = raw
	card.Domain = base.Hostname()
	if img != "" {
		if pixels, _, err := fetchPreviewPart(ctx, client, img, 4<<20); err == nil {
			card.Image = a.thumbnail(pixels)
		}
	}
	return card
}

// Only authenticated editor requests may populate the cache. Public rendering
// uses the snapshot stored with the entry, even if the destination disappears.
func (a *App) linkCard(ctx context.Context, raw string, fetch bool) *LinkPreview {
	dir := filepath.Join(a.dir, "link-cache")
	path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(raw))))
	cached := func() (*LinkPreview, bool) {
		info, err := os.Stat(path)
		if err != nil {
			return nil, false
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, false
		}
		var card *LinkPreview
		if json.Unmarshal(b, &card) != nil {
			return nil, false
		}
		age := time.Since(info.ModTime())
		if card == nil {
			return nil, age < 5*time.Minute
		}
		return card, card.URL == raw && age < 24*time.Hour
	}
	if card, ok := cached(); ok || !fetch {
		return card
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	select {
	case a.previewSlot <- struct{}{}:
		defer func() { <-a.previewSlot }()
	case <-ctx.Done():
		return nil
	}
	if card, ok := cached(); ok {
		return card
	}
	card := a.fetchCard(ctx, raw)
	if ctx.Err() == nil && os.MkdirAll(dir, 0700) == nil {
		temp := path + ".tmp"
		if os.WriteFile(temp, []byte(encode(card)), 0600) == nil {
			_ = os.Rename(temp, path)
		}
	}
	return card
}
func (a *App) preparePreview(ctx context.Context, e *Entry, fetch bool) string {
	raw := firstLink(*e)
	e.Preview = nil
	if raw == "" {
		e.HiddenURL = ""
		return raw
	}
	if raw == e.HiddenURL {
		return raw
	}
	e.HiddenURL = ""
	if e.ID != 0 {
		prior, err := get(a.db, "id=?", e.ID)
		if err == nil && prior.Preview != nil && prior.Preview.URL == raw {
			e.Preview = prior.Preview
			return raw
		}
	}
	e.Preview = a.linkCard(ctx, raw, fetch)
	return raw
}
