// Package weburl accepts the web links that posts may show to users.
package weburl

import (
	"net/url"
	"strings"
	"unicode"
)

// Clean returns a normalized HTTP or HTTPS URL, or an empty string. It rejects
// sign-in details because "https://bank.example@evil.example" misleads readers.
func Clean(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.ContainsFunc(raw, func(r rune) bool {
		return r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return ""
	}
	link, err := url.Parse(raw)
	if err != nil || link.Hostname() == "" || link.Opaque != "" || link.User != nil ||
		(link.Scheme != "http" && link.Scheme != "https") {
		return ""
	}
	link.Host = strings.ToLower(link.Host)
	return link.String()
}
