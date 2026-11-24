package httpaddress

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Server accepts a bare host or host:port as HTTP. The Agent derives its
// WebSocket transport URL separately from this persistent HTTP(S) address.
func Server(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := parse(raw)
	if err != nil {
		return "", err
	}
	if u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return "", fmt.Errorf("server URL must contain only a host and optional path")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// Kiosk permits an empty address and preserves the original URL, including any
// percent-encoded path, query, or fragment used by the startup page.
func Kiosk(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if _, err := parse(raw); err != nil {
		return "", err
	}
	return raw, nil
}

func parse(raw string) (*url.URL, error) {
	if strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return nil, fmt.Errorf("invalid characters in URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" ||
		strings.HasSuffix(u.Host, ":") || strings.ContainsAny(u.Host, " \"'<>") ||
		strings.ContainsRune(u.Hostname(), ':') && !strings.HasPrefix(u.Host, "[") {
		return nil, fmt.Errorf("invalid HTTP(S) host")
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return nil, fmt.Errorf("invalid HTTP(S) port")
		}
	}
	return u, nil
}
