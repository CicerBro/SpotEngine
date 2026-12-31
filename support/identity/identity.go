package identity

import (
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var externalID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,254}$`)

func ValidExternalID(id string) bool {
	return externalID.MatchString(id)
}

func Normalize(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// ValidName accepts a nonempty name without control characters.
func ValidName(name string, limit int) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= limit && !strings.ContainsFunc(name, unicode.IsControl)
}

func ValidEmail(email string) bool {
	if !ValidName(email, 255) {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email
}
