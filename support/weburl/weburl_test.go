package weburl

import "testing"

func TestClean(t *testing.T) {
	for raw, want := range map[string]string{
		" HTTPS://Example.COM/Path?q=1 ":     "https://example.com/Path?q=1",
		"http://example.com:8080":            "http://example.com:8080",
		"":                                   "",
		"javascript:alert(1)":                "",
		"//example.com/path":                 "",
		"data:text/html;base64,abc":          "",
		"https://":                           "",
		"https://:80":                        "",
		"https://example.com/a b":            "",
		"https://example.com\\@evil.example": "",
		"https://bank.example@evil.example":  "",
	} {
		if got := Clean(raw); got != want {
			t.Errorf("Clean(%q) = %q, want %q", raw, got, want)
		}
	}
}
