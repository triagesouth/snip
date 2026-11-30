package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// in-memory store for the handler tests
type fakeStore struct {
	links map[string]*Link
	hits  []Hit
}

func newFakeStore() *fakeStore { return &fakeStore{links: map[string]*Link{}} }

func (f *fakeStore) CreateLink(_ context.Context, n NewLink) (Link, error) {
	code := "abc123"
	if n.Code != nil {
		code = *n.Code
	}
	if _, ok := f.links[code]; ok {
		return Link{}, ErrCodeTaken
	}
	if !strings.HasPrefix(n.URL, "http") {
		return Link{}, &InvalidInputError{Detail: "url must start with http:// or https://"}
	}
	l := &Link{Code: code, TargetURL: n.URL, ExpiresAt: n.ExpiresAt, MaxClicks: n.MaxClicks, Status: "active"}
	f.links[code] = l
	return *l, nil
}

func (f *fakeStore) Hit(_ context.Context, h Hit) (string, string, error) {
	f.hits = append(f.hits, h)
	l, ok := f.links[h.Code]
	switch {
	case !ok:
		return "not_found", "", nil
	case l.Disabled:
		return "disabled", "", nil
	}
	l.ClickCount++
	return "ok", l.TargetURL, nil
}

func (f *fakeStore) ListLinks(context.Context, int) ([]Link, error) {
	out := []Link{}
	for _, l := range f.links {
		out = append(out, *l)
	}
	return out, nil
}

func (f *fakeStore) GetLink(_ context.Context, code string) (Link, error) {
	if l, ok := f.links[code]; ok {
		return *l, nil
	}
	return Link{}, ErrNotFound
}

func (f *fakeStore) SetDisabled(_ context.Context, code string, d bool) (Link, error) {
	l, ok := f.links[code]
	if !ok {
		return Link{}, ErrNotFound
	}
	l.Disabled = d
	return *l, nil
}

func (f *fakeStore) DeleteLink(_ context.Context, code string) error {
	if _, ok := f.links[code]; !ok {
		return ErrNotFound
	}
	delete(f.links, code)
	return nil
}

func (f *fakeStore) Daily(context.Context, string, int) ([]DayStat, error) {
	return []DayStat{{Day: "2026-01-01", Clicks: 3, Visitors: 2}}, nil
}

func (f *fakeStore) TopReferrers(context.Context, string, int, int) ([]Referrer, error) {
	return []Referrer{{Host: "github.com", Clicks: 3}}, nil
}

var fixedNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newTestServer(token string) (*Server, *fakeStore) {
	store := newFakeStore()
	return &Server{
		store:   store,
		token:   token,
		salt:    []byte("salt"),
		baseURL: "http://sn.ip",
		now:     func() time.Time { return fixedNow },
	}, store
}

func do(t *testing.T, h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCreateAndRedirect(t *testing.T) {
	srv, store := newTestServer("")
	h := srv.Routes()

	rec := do(t, h, "POST", "/api/links", `{"url":"https://example.com","code":"docs","expires_in":"7d"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: got %d %s", rec.Code, rec.Body)
	}
	var created linkResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ShortURL != "http://sn.ip/docs" {
		t.Errorf("short url = %q", created.ShortURL)
	}
	if want := fixedNow.Add(7 * 24 * time.Hour); !created.ExpiresAt.Equal(want) {
		t.Errorf("expires_at = %v, want %v", created.ExpiresAt, want)
	}

	rec = do(t, h, "GET", "/docs", "", "Referer", "https://www.GitHub.com/x", "User-Agent", "Mozilla/5.0 Firefox/130.0")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://example.com" {
		t.Fatalf("redirect: got %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("redirect must not be cached")
	}
	hit := store.hits[len(store.hits)-1]
	if hit.Referrer != "github.com" || hit.Browser != "Firefox" || len(hit.VisitorHash) != 16 {
		t.Errorf("hit = %+v", hit)
	}
}

func TestRedirectStatuses(t *testing.T) {
	srv, store := newTestServer("")
	h := srv.Routes()
	store.links["off"] = &Link{Code: "off", TargetURL: "https://x.org", Disabled: true}

	if rec := do(t, h, "GET", "/nope", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown code: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/off", ""); rec.Code != http.StatusGone {
		t.Errorf("disabled code: %d", rec.Code)
	}
	before := len(store.hits)
	if rec := do(t, h, "GET", "/a.b", ""); rec.Code != http.StatusNotFound {
		t.Errorf("invalid code: %d", rec.Code)
	}
	if len(store.hits) != before {
		t.Error("invalid codes should not hit the database")
	}
}

func TestCreateValidation(t *testing.T) {
	srv, _ := newTestServer("")
	h := srv.Routes()
	cases := map[string]struct {
		body string
		want int
	}{
		"missing url":     {`{}`, 400},
		"bad code":        {`{"url":"https://a.io","code":"a b"}`, 400},
		"reserved code":   {`{"url":"https://a.io","code":"API"}`, 400},
		"bad duration":    {`{"url":"https://a.io","expires_in":"soon"}`, 400},
		"negative expiry": {`{"url":"https://a.io","expires_in":"-1h"}`, 400},
		"unknown field":   {`{"url":"https://a.io","foo":1}`, 400},
		"db rejects url":  {`{"url":"ftp://a.io"}`, 400},
		"valid":           {`{"url":"https://a.io","code":"ok-1"}`, 201},
		"duplicate code":  {`{"url":"https://a.io","code":"ok-1"}`, 409},
	}
	// "duplicate" needs "valid" to run first
	for _, name := range []string{"missing url", "bad code", "reserved code", "bad duration", "negative expiry",
		"unknown field", "db rejects url", "valid", "duplicate code"} {
		c := cases[name]
		if rec := do(t, h, "POST", "/api/links", c.body); rec.Code != c.want {
			t.Errorf("%s: got %d want %d (%s)", name, rec.Code, c.want, rec.Body)
		}
	}
}

func TestAuth(t *testing.T) {
	srv, _ := newTestServer("secret")
	h := srv.Routes()
	if rec := do(t, h, "GET", "/api/links", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/api/links", "", "Authorization", "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/api/links", "", "Authorization", "Bearer secret"); rec.Code != http.StatusOK {
		t.Errorf("right token: %d", rec.Code)
	}
	// redirects stay public
	if rec := do(t, h, "GET", "/whatever", ""); rec.Code != http.StatusNotFound {
		t.Errorf("redirect with token set: %d", rec.Code)
	}
}

func TestDisableDeleteAndStats(t *testing.T) {
	srv, _ := newTestServer("")
	h := srv.Routes()
	do(t, h, "POST", "/api/links", `{"url":"https://a.io","code":"x-1"}`)

	if rec := do(t, h, "PATCH", "/api/links/x-1", `{"disabled":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"disabled":true`) {
		t.Errorf("disable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/api/links/x-1/stats?days=7", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "github.com") {
		t.Errorf("stats: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "DELETE", "/api/links/x-1", ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d", rec.Code)
	}
	if rec := do(t, h, "DELETE", "/api/links/x-1", ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete twice: %d", rec.Code)
	}
}

func TestQRCode(t *testing.T) {
	srv, _ := newTestServer("")
	h := srv.Routes()
	do(t, h, "POST", "/api/links", `{"url":"https://a.io","code":"qr-me"}`)

	rec := do(t, h, "GET", "/qr-me/qr?size=4", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("qr: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("not a png: %v", err)
	}
	if img.Bounds().Dx() < 50 {
		t.Errorf("image too small: %v", img.Bounds())
	}
	if rec := do(t, h, "GET", "/nope/qr", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown code: %d", rec.Code)
	}
}

func TestHelpers(t *testing.T) {
	if d, _ := parseDuration("3d"); d != 72*time.Hour {
		t.Errorf("3d = %v", d)
	}
	if d, _ := parseDuration("90m"); d != 90*time.Minute {
		t.Errorf("90m = %v", d)
	}
	ua := map[string]string{
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/130.0 Safari/537.36 Edg/130.0": "Edge",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/130.0 Safari/537.36":           "Chrome",
		"Mozilla/5.0 (iPhone) AppleWebKit/605.1.15 Version/18.0 Mobile Safari/604.1":            "Safari",
		"Googlebot/2.1": "Bot",
		"":              "",
	}
	for in, want := range ua {
		if got := browserFamily(in); got != want {
			t.Errorf("browserFamily(%q) = %q, want %q", in, got, want)
		}
	}
	a := visitorHash([]byte("s"), "1.2.3.4", "ua", fixedNow)
	b := visitorHash([]byte("s"), "1.2.3.4", "ua", fixedNow.Add(24*time.Hour))
	if string(a) == string(b) {
		t.Error("visitor hash should change every day")
	}
	if referrerHost("not a url") != "" || referrerHost("https://www.Reddit.com/r/x") != "reddit.com" {
		t.Error("referrerHost")
	}
}
