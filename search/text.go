package search

import (
	"regexp"
	"strings"
	"unicode"
)

// PostgreSQL reads "The.Daily.Show" as one host name, "-12" as a number and
// "<b>" as a tag. The index and queries treat these characters as spaces.
const wordSeparators = ".-+/~<"

const titleVector = "to_tsvector('simple', translate(title, '.-+/~<', '      '))"

var stripWildcards = strings.NewReplacer("*", "", "%", "")

var searchTerm = regexp.MustCompile(`(-?)(?:"([^"]*)"?|([^\s\p{Z}"]+))`)

// textQuery returns to_tsquery input for the search syntax: quotes for a
// phrase, a leading minus to exclude, "or" for alternatives and a trailing * or
// % for a prefix. Joined words such as "WEB-DL" need not form a phrase, because
// checking the word order of a common phrase reads every matching spot.
func textQuery(text string) string {
	var query strings.Builder
	operator := " & "
	for _, match := range searchTerm.FindAllStringSubmatch(text, -1) {
		if strings.EqualFold(match[0], "or") {
			operator = " | "
			continue
		}
		words := joinWords(match[2], " <-> ") + joinWords(match[3], " & ")
		if words == "" {
			continue
		}
		if query.Len() > 0 {
			query.WriteString(operator)
		}
		if match[1] != "" {
			query.WriteByte('!')
		}
		query.WriteString("(" + words + ")")
		operator = " & "
	}

	return query.String()
}

func joinWords(text, operator string) string {
	var words []string
	for _, word := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(wordSeparators+`'\`, r)
	}) {
		// Words without a letter or digit have no position in the index.
		if !strings.ContainsFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
			continue
		}
		quoted := "'" + stripWildcards.Replace(word) + "'"
		if strings.HasSuffix(word, "*") || strings.HasSuffix(word, "%") {
			quoted += ":*"
		}
		words = append(words, quoted)
	}

	return strings.Join(words, operator)
}
