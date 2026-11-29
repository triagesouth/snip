package main

import (
	"crypto/sha256"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// visitorHash identifies a visitor for one day without storing their IP.
// The daily salt rotation means visitors can't be tracked across days.
func visitorHash(salt []byte, ip, userAgent string, day time.Time) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(day.UTC().Format("2006-01-02")))
	h.Write([]byte{0})
	h.Write([]byte(ip))
	h.Write([]byte{0})
	h.Write([]byte(userAgent))
	return h.Sum(nil)[:16]
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			first, _, _ := strings.Cut(fwd, ",")
			return strings.TrimSpace(first)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func referrerHost(ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// browserFamily turns a User-Agent into a rough browser name. Order matters:
// Edge and Opera also contain "Chrome", Chrome also contains "Safari".
func browserFamily(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case l == "":
		return ""
	case strings.Contains(l, "bot") || strings.Contains(l, "crawler") || strings.Contains(l, "spider"):
		return "Bot"
	case strings.Contains(l, "edg/"):
		return "Edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		return "Opera"
	case strings.Contains(l, "firefox/"):
		return "Firefox"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios/"):
		return "Chrome"
	case strings.Contains(l, "safari/"):
		return "Safari"
	case strings.Contains(l, "curl/"):
		return "curl"
	}
	return "Other"
}
