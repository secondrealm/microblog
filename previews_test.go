package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
)

type previewMock func(*http.Request) (*http.Response, error)

func (f previewMock) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPreviewSafety(t *testing.T) {
	for _, raw := range []string{"file:///etc/hosts", "http://localhost/", "http://127.0.0.1", "https://10.1.1.1", "http://[::ffff:127.0.0.1]/", "http://169.254.169.254", "http://[::1]/", "https://a:b@example.org", "http://example.org:9999", "http://foo.local"} {
		u, err := url.Parse(raw)
		check(err)
		require(t, !previewURL(u), raw)
	}
	for _, ip := range []string{"100.64.0.1", "192.168.0.12", "172.16.1.1", "fc00::1", "fe80::1", "::", "224.0.0.1"} {
		require(t, !publicAddress(netip.MustParseAddr(ip)), ip)
	}
	calls := 0
	client := previewClient(previewMock(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{Request: r, StatusCode: 302, Header: http.Header{"Location": []string{"http://127.0.0.1/secret"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	_, _, err := fetchPreviewPart(context.Background(), client, "https://example.org", 128)
	require(t, err != nil && calls == 1, "redirect was followed")
	require(t, firstLink(Entry{Body: "`https://example.org`\n\n![image](https://image.example.org/a.png)"}) == "", "code or image preview")
	require(t, firstLink(Entry{Body: "Read https://example.org/news."}) == "https://example.org/news", "bare URL")
	require(t, firstLink(Entry{Body: "[Title](https://example.org/a?b=1&c=2)"}) == "https://example.org/a?b=1&c=2", "markdown URL")
}
func TestPreviewLifecycle(t *testing.T) {
	a := testApp(t)
	ctx := context.Background()
	calls := 0
	var imageData bytes.Buffer
	check(png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 40, 30))))
	a.previewTransport = previewMock(func(r *http.Request) (*http.Response, error) {
		calls++
		data := []byte(`<!DOCTYPE html><head><title>Fallback</title><meta property="og:title" content="A &amp; B"><meta name="description" content="Test description"><meta property="og:image" content="/cover.png"></head>`)
		if r.URL.Path == "/cover.png" {
			data = imageData.Bytes()
		}
		return &http.Response{Request: r, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	const raw = "https://example.org/story"
	e := Entry{Kind: "note", Body: raw}
	a.preparePreview(ctx, &e, true)
	card := e.Preview
	require(t, card != nil && card.Title == "A & B" && card.Description == "Test description" && card.Image != "" && calls == 2, "metadata", card, calls)
	a.linkCard(ctx, raw, true)
	require(t, calls == 2, "cache miss")
	check(a.save(&e, "draft", nil, defaults()))
	request := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.routes("").ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	require(t, request("/media/"+card.Image).Code == 404, "draft image leak")
	check(a.save(&e, "publish", nil, defaults()))
	require(t, request("/media/"+card.Image).Code == 200, "missing image")
	for _, p := range []string{"/blog", "/notes", e.Path()} {
		b := request(p).Body.String()
		require(t, strings.Contains(b, `class="link-card"`) && strings.Contains(b, "A &amp; B"), "missing card", p)
	}
	e.HiddenURL = raw
	a.preparePreview(ctx, &e, true)
	check(a.save(&e, "update", nil, defaults()))
	require(t, e.Preview == nil && request("/media/"+card.Image).Code == 404, "removed preview exposed")
	require(t, calls == 2, "unexpected remote fetch")
}

func TestUnavailablePreviewCanPublish(t *testing.T) {
	a := testApp(t)
	a.previewTransport = previewMock(func(*http.Request) (*http.Response, error) { return nil, errPreview })
	e := Entry{Kind: "note", Body: "https://example.org/broken"}
	a.preparePreview(context.Background(), &e, true)
	check(a.save(&e, "publish", nil, defaults()))
	require(t, e.Live && e.Preview == nil && e.Body == "https://example.org/broken", "failed preview blocked publication")
}

func TestLiveLinkPreview(t *testing.T) {
	if os.Getenv("MICROBLOG_LIVE_PREVIEW_TEST") != "1" {
		t.Skip("optional network check")
	}
	a := testApp(t)
	card := a.linkCard(context.Background(), "https://go.dev/", true)
	require(t, card != nil && card.Title != "" && card.Image != "", "expected public metadata and thumbnail", card)
}
