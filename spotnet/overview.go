// Package spotnet parses Spotnet metadata independently of the NNTP transport.
package spotnet

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNotSpot          = errors.New("not a Spotnet overview")
	ErrInvalidProof     = fmt.Errorf("%w: invalid message ID proof of work", ErrNotSpot)
	ErrMissingXML       = errors.New("missing Spotnet X-XML header")
	ErrMalformedXML     = errors.New("malformed Spotnet XML")
	ErrUnusableNZB      = errors.New("no usable Spotnet NZB references")
	ErrInvalidMessageID = errors.New("invalid NNTP message ID")
	ErrLimit            = errors.New("Spotnet metadata limit exceeded")
)

const (
	defaultHeaderBytes = 1 << 20
	defaultHeaderLines = 4096
	defaultSegments    = 1024
	maxFutureOffset    = 24 * time.Hour
)

// Parser's zero value uses bounded defaults and trusts no global moderator keys.
type Parser struct {
	Now                          func() time.Time
	ModeratorKeys                []PublicKey
	VerifyLegacyPosterSignatures bool
	MaxHeaderBytes               int
	MaxHeaderLines               int
	MaxSegments                  int
}

type Spot struct {
	MessageID        string
	Poster           string
	Title            string
	Description      string
	Tag              string
	Website          string
	CategoryCode     string
	PosterKeyID      string
	OwnerFingerprint string
	XMLSignature     string
	Subcategories    []string
	ImageSegments    []string
	NZBSegments      []string
	Identifiers      []string
	FileSize         int64
	PostedAt         time.Time
	Verified         bool
}

type Overview struct {
	Spot       Spot
	Moderation *Moderation
}

// Moderation describes an authenticated command. Authorization against the
// target's posting time and owner belongs to the caller.
type Moderation struct {
	MessageID         string
	TargetMessageID   string
	Command           string
	Poster            string
	SignerID          string
	SignerFingerprint string
	PostedAt          time.Time
	GlobalModerator   bool
}

// ParseOverview accepts the four wire values from an NNTP overview row.
// ErrInvalidProof returns the source metadata only for matching historical rows.
func (p Parser) ParseOverview(subject, from, date, messageID string) (Overview, error) {
	budget := positiveOr(p.MaxHeaderBytes, defaultHeaderBytes)
	for _, field := range []string{subject, from, date, messageID} {
		if len(field) > budget {
			return Overview{}, ErrLimit
		}
		budget -= len(field)
	}

	poster, address, ok := strings.Cut(strings.TrimSpace(from), "<")
	address, closed := strings.CutSuffix(address, ">")
	at := strings.LastIndexByte(address, '@')
	if !ok || !closed || at <= 0 {
		return Overview{}, ErrNotSpot
	}
	domain := address[at+1:]
	fields := strings.Split(domain, ".")
	if len(fields) < 6 || len(fields[0]) < 2 {
		return Overview{}, ErrNotSpot
	}

	category, key := fields[0][0], fields[0][1]
	if category < '1' || category > '4' || key < '0' || key > '7' {
		return Overview{}, ErrNotSpot
	}
	messageID, err := NormalizeMessageID(messageID)
	if err != nil {
		return Overview{}, err
	}

	rawPoster := strings.TrimSpace(poster)
	poster = shorten(headerText(rawPoster), 255)
	decodedSubject := headerText(subject)
	now := p.now()
	size := nonnegativeInt(fields[1])
	signature := fields[len(fields)-1]
	unsignedDomain := domain[:len(domain)-len(signature)-1]
	if key == '2' {
		command := parseModerationSubject(decodedSubject, fields[3], now)
		if command != nil {
			command.MessageID, command.Poster = messageID, poster
			payload := strings.TrimSpace(subject) + unsignedDomain + rawPoster
			if p.authenticateModeration(command, payload, signature, address[:at], size) {
				return Overview{Moderation: command}, nil
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(decodedSubject), "dispose ") {
		return Overview{}, ErrNotSpot
	}

	title, tag, _ := strings.Cut(decodedSubject, "|")
	title = strings.TrimSpace(title)
	if title == "" {
		return Overview{}, ErrNotSpot
	}
	if (key == '3' || key == '4') && !verifySignature(title+unsignedDomain+rawPoster, signature, clientKey(key)) {
		return Overview{}, ErrNotSpot
	}
	title = shorten(title, 500)
	tag = shorten(strings.TrimSpace(tag), 255)
	categoryCode := string([]byte{'0', category})
	overview := Overview{
		Spot: Spot{
			MessageID:    messageID,
			Poster:       poster,
			Title:        title,
			Tag:          tag,
			CategoryCode: categoryCode,
			Subcategories: normalizeSubcategories(
				categoryCode, overviewSubcategory.FindAllString(fields[0][2:], -1),
			),
			Identifiers: ExtractIdentifiers(title, tag),
			FileSize:    size,
			PostedAt:    postingDate(date, now),
		},
	}
	if key == '7' {
		if !validProofOfWork(messageID) {
			return overview, ErrInvalidProof
		}
		modulus, _, _ := strings.Cut(address[:at], ".")
		public := (PublicKey{Modulus: modulus, Exponent: "AQAB"}).rsaKey(p.VerifyLegacyPosterSignatures)
		// Legacy clients sign the original title bytes before display conversion to UTF-8.
		signedTitle, _, _ := strings.Cut(decodeWords(subject, false), "|")
		if verifySignature(strings.TrimSpace(signedTitle)+unsignedDomain+rawPoster, signature, public) {
			overview.Spot.OwnerFingerprint = fingerprint(public)
		}
	}
	return overview, nil
}

// NormalizeMessageID returns the bare identifier, retaining its case.
func NormalizeMessageID(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", ErrInvalidMessageID
	}
	value = strings.Trim(value, " \t")
	if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		value = value[1 : len(value)-1]
	}
	at := strings.IndexByte(value, '@')
	if len(value) > 248 || at < 1 || at == len(value)-1 || strings.LastIndexByte(value, '@') != at {
		return "", ErrInvalidMessageID
	}
	for i := range len(value) {
		b := value[i]
		if b < '!' || b > '~' || b == '<' || b == '>' {
			return "", ErrInvalidMessageID
		}
	}
	return value, nil
}

var (
	overviewSubcategory = regexp.MustCompile(`(?i)[abcdz][0-9]+`)
	shortSubcategory    = regexp.MustCompile(`^([a-z])([0-9]{1,2})$`)
	currentSubcategory  = regexp.MustCompile(`^([0-9]{2})([a-z])([0-9]{1,2})$`)
	legacySubcategory   = regexp.MustCompile(`^z([0-3])([a-z])([0-9]{1,2})$`)
)

func normalizeSubcategories(category string, raw []string) []string {
	var values []string
	seen := make(map[string]bool)
	for _, value := range raw {
		value = strings.ToLower(strings.TrimSpace(value))
		switch {
		case shortSubcategory.MatchString(value):
			value = category + value[:1] + padNumber(value[1:])
		case currentSubcategory.MatchString(value):
			value = value[:3] + padNumber(value[3:])
		case legacySubcategory.MatchString(value):
			value = string([]byte{'0', value[1] + 1, value[2]}) + padNumber(value[3:])
		default:
			continue
		}
		if !seen[value] {
			values = append(values, value)
			seen[value] = true
		}
	}
	return values
}

func padNumber(value string) string {
	if len(value) == 1 {
		return "0" + value
	}
	return value
}

func nonnegativeInt(s string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func shorten(s string, maxRunes int) string {
	for i := range s {
		if maxRunes == 0 {
			return s[:i]
		}
		maxRunes--
	}
	return s
}

func positiveOr(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}

func (p Parser) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC().Truncate(time.Second)
	}
	return time.Now().UTC().Truncate(time.Second)
}

// ParseReport reads "REPORT <spot-message-id> title" from a report overview.
func ParseReport(subject, messageID string) (report, target string, ok bool) {
	if len(subject) > defaultHeaderBytes || strings.ContainsAny(subject, "\r\n") {
		return "", "", false
	}
	fields := strings.Fields(headerText(subject))
	if len(fields) < 3 || !strings.EqualFold(fields[0], "REPORT") ||
		!strings.HasPrefix(fields[1], "<") || !strings.HasSuffix(fields[1], ">") {
		return "", "", false
	}
	report, err := NormalizeMessageID(messageID)
	if err != nil {
		return "", "", false
	}
	target, err = NormalizeMessageID(fields[1])
	if err != nil || target == report {
		return "", "", false
	}
	return report, target, true
}
