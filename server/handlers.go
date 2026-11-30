package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"
)

var codePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// these would clash with our own routes
var reservedCodes = map[string]bool{"api": true, "healthz": true}

type Server struct {
	store      Store
	token      string
	salt       []byte
	baseURL    string
	trustProxy bool
	now        func() time.Time
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /{code}", s.redirect)
	mux.HandleFunc("GET /{code}/qr", s.qrCode)

	mux.Handle("POST /api/links", s.auth(s.createLink))
	mux.Handle("GET /api/links", s.auth(s.listLinks))
	mux.Handle("GET /api/links/{code}", s.auth(s.getLink))
	mux.Handle("PATCH /api/links/{code}", s.auth(s.updateLink))
	mux.Handle("DELETE /api/links/{code}", s.auth(s.deleteLink))
	mux.Handle("GET /api/links/{code}/stats", s.auth(s.stats))
	return mux
}

func (s *Server) home(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "snip - URL shortener. See /api/links.")
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !codePattern.MatchString(code) {
		http.NotFound(w, r)
		return
	}

	ua := r.UserAgent()
	status, target, err := s.store.Hit(r.Context(), Hit{
		Code:        code,
		VisitorHash: visitorHash(s.salt, clientIP(r, s.trustProxy), ua, s.now()),
		Referrer:    referrerHost(r.Referer()),
		Browser:     browserFamily(ua),
	})
	if err != nil {
		slog.Error("hit failed", "code", code, "err", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}

	// no caching, otherwise repeat visits don't count
	w.Header().Set("Cache-Control", "no-store")
	switch status {
	case "ok":
		http.Redirect(w, r, target, http.StatusFound)
	case "not_found":
		http.NotFound(w, r)
	default:
		messages := map[string]string{
			"disabled":      "This link has been disabled.",
			"expired":       "This link has expired.",
			"limit_reached": "This link has reached its click limit.",
		}
		http.Error(w, messages[status], http.StatusGone)
	}
}

// png of the short url, ?size=4..20 sets the pixels per module
func (s *Server) qrCode(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !codePattern.MatchString(code) {
		http.NotFound(w, r)
		return
	}
	if _, err := s.store.GetLink(r.Context(), code); err != nil {
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
		} else {
			internalError(w, err)
		}
		return
	}
	c, err := qr.Encode(s.baseURL+"/"+code, qr.M)
	if err != nil {
		internalError(w, err)
		return
	}
	c.Scale = intParam(r, "size", 8, 4, 20)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(c.PNG())
}

type linkResponse struct {
	Link
	ShortURL string `json:"short_url"`
}

func (s *Server) withShortURL(l Link) linkResponse {
	return linkResponse{Link: l, ShortURL: s.baseURL + "/" + l.Code}
}

type createRequest struct {
	URL       string  `json:"url"`
	Code      *string `json:"code"`
	ExpiresIn *string `json:"expires_in"`
	MaxClicks *int32  `json:"max_clicks"`
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if req.Code != nil && !codePattern.MatchString(*req.Code) {
		writeError(w, http.StatusBadRequest, "code must be 3-32 characters: letters, digits, - or _")
		return
	}
	if req.Code != nil && reservedCodes[strings.ToLower(*req.Code)] {
		writeError(w, http.StatusBadRequest, "this code is reserved")
		return
	}

	n := NewLink{URL: req.URL, Code: req.Code, MaxClicks: req.MaxClicks}
	if req.ExpiresIn != nil {
		d, err := parseDuration(*req.ExpiresIn)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, `expires_in must be a positive duration like "2h" or "7d"`)
			return
		}
		t := s.now().Add(d)
		n.ExpiresAt = &t
	}

	link, err := s.store.CreateLink(r.Context(), n)
	var invalid *InvalidInputError
	switch {
	case errors.Is(err, ErrCodeTaken):
		writeError(w, http.StatusConflict, "this code is already taken")
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Detail)
	case err != nil:
		internalError(w, err)
	default:
		writeJSON(w, http.StatusCreated, s.withShortURL(link))
	}
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	limit := intParam(r, "limit", 50, 1, 500)
	links, err := s.store.ListLinks(r.Context(), limit)
	if err != nil {
		internalError(w, err)
		return
	}
	out := make([]linkResponse, len(links))
	for i, l := range links {
		out[i] = s.withShortURL(l)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getLink(w http.ResponseWriter, r *http.Request) {
	link, err := s.store.GetLink(r.Context(), r.PathValue("code"))
	if s.handleLookupErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, s.withShortURL(link))
}

func (s *Server) updateLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Disabled *bool `json:"disabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Disabled == nil {
		writeError(w, http.StatusBadRequest, "nothing to update (supported: disabled)")
		return
	}
	link, err := s.store.SetDisabled(r.Context(), r.PathValue("code"), *req.Disabled)
	if s.handleLookupErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, s.withShortURL(link))
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteLink(r.Context(), r.PathValue("code"))
	if s.handleLookupErr(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	link, err := s.store.GetLink(r.Context(), code)
	if s.handleLookupErr(w, err) {
		return
	}
	days := intParam(r, "days", 30, 1, 365)
	daily, err := s.store.Daily(r.Context(), code, days)
	if err != nil {
		internalError(w, err)
		return
	}
	refs, err := s.store.TopReferrers(r.Context(), code, days, 10)
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"link":      s.withShortURL(link),
		"days":      days,
		"daily":     daily,
		"referrers": refs,
	})
}

func (s *Server) handleLookupErr(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "link not found")
	default:
		internalError(w, err)
	}
	return true
}

func (s *Server) auth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token != "" {
			given, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(given), []byte(s.token)) != 1 {
				writeError(w, http.StatusUnauthorized, "missing or wrong token")
				return
			}
		}
		next(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func internalError(w http.ResponseWriter, err error) {
	slog.Error("request failed", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func intParam(r *http.Request, name string, def, min, max int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	return clamp(v, min, max)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// like time.ParseDuration but also takes "7d"
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, err
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}
