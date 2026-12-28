package identity

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

func Normalize(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func ValidEmail(email string) bool {
	if email == "" || !utf8.ValidString(email) || utf8.RuneCountInString(email) > 255 || strings.ContainsFunc(email, unicode.IsControl) {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email
}
