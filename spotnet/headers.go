package spotnet

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/ianaindex"
)

// ParseHEAD parses a complete, de-stuffed HEAD reply without line endings.
// Callers should leave a spot pending if its reply was interrupted.
func (p Parser) ParseHEAD(lines [][]byte) (Spot, error) {
	headers, err := p.headFields(lines)
	if err != nil {
		return Spot{}, err
	}
	var messageID string
	if value, present := headers["message-id"]; present {
		messageID, err = NormalizeMessageID(value)
		if err != nil {
			return Spot{}, err
		}
	}

	payload := decodeWireField(headers["x-xml"])
	if strings.TrimSpace(payload) == "" {
		return Spot{}, ErrMissingXML
	}
	spot, err := p.parsePosting(payload, headers)
	if err != nil {
		return Spot{}, err
	}
	spot.MessageID = messageID
	spot.XMLSignature = strings.TrimSpace(decodeWireField(headers["x-xml-signature"]))

	key := publicKeyFromXML(decodeWireField(headers["x-user-key"]))
	spot.PosterKeyID, _ = SpotterID(key.Modulus)
	if publicKey := key.rsaKey(p.VerifyLegacyPosterSignatures); verifySignature(payload, spot.XMLSignature, publicKey) {
		spot.Verified = true
		spot.OwnerFingerprint = fingerprint(publicKey)
	}
	return spot, nil
}

func (p Parser) headFields(lines [][]byte) (map[string]string, error) {
	if len(lines) > positiveOr(p.MaxHeaderLines, defaultHeaderLines) {
		return nil, ErrLimit
	}
	budget := positiveOr(p.MaxHeaderBytes, defaultHeaderBytes)
	fields := make(map[string]*strings.Builder)
	current := ""
	for _, line := range lines {
		if len(line) >= budget {
			return nil, ErrLimit
		}
		budget -= len(line) + 1
		if len(line) == 0 {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			if field := fields[current]; field != nil {
				if current == "from" || current == "date" || current == "message-id" {
					field.WriteByte(' ')
				}
				field.Write(bytes.TrimLeft(line, " \t"))
			}
			continue
		}
		name, value, hasColon := bytes.Cut(line, []byte{':'})
		if !hasColon {
			current = ""
			continue
		}
		current = strings.ToLower(string(name))
		switch current {
		case "x-xml", "x-xml-signature", "x-user-key":
			if fields[current] == nil {
				fields[current] = new(strings.Builder)
			}
		case "message-id", "message_id", "from", "date":
			if current == "message_id" {
				current = "message-id"
			}
			if current == "message-id" && fields[current] != nil {
				return nil, ErrInvalidMessageID
			}
			fields[current] = new(strings.Builder)
		default:
			current = ""
		}
		if field := fields[current]; field != nil {
			field.Write(bytes.TrimLeft(value, " \t"))
		}
	}
	headers := make(map[string]string, len(fields))
	for name, field := range fields {
		headers[name] = field.String()
	}
	return headers, nil
}

var (
	mimeWord    = regexp.MustCompile(`(?i)=\?[^?\x00-\x20]+\?[bq]\?[^?\r\n]*\?=`)
	mimeDecoder = &mime.WordDecoder{CharsetReader: charsetReader}
)

func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "utf8":
		return r, nil
	case "latin1", "latin-1", "iso8859-1":
		return charmap.ISO8859_1.NewDecoder().Reader(r), nil
	case "cp1252":
		return charmap.Windows1252.NewDecoder().Reader(r), nil
	}
	characterSet, err := ianaindex.IANA.Encoding(charset)
	if err != nil || characterSet == nil {
		return nil, errors.New("unsupported Spotnet character encoding")
	}
	return characterSet.NewDecoder().Reader(r), nil
}

// XMLCharsetReader decodes the encoding that an XML declaration names. After a
// UTF-16 byte order mark the input is already UTF-8.
func XMLCharsetReader(utf16BOM bool) func(string, io.Reader) (io.Reader, error) {
	if !utf16BOM {
		return charsetReader
	}
	return func(label string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "utf-16", "utf-16be", "utf-16le":
			return input, nil
		}
		return nil, errors.New("XML character encoding conflicts with UTF-16 BOM")
	}
}

// X-XML can itself contain text that looks like encoded words. Only words
// framing the header value indicate transport encoding.
func decodeWireField(value string) string {
	if !strings.HasPrefix(value, "=?") {
		return value
	}
	return decodeWords(value, false)
}

func headerText(value string) string {
	return strings.ReplaceAll(decodeWords(value, true), "\x00", "\uFFFD")
}

func decodeWords(value string, fallbackLatin1 bool) string {
	plain := func(s string) string {
		if fallbackLatin1 && !utf8.ValidString(s) {
			decoded, _ := charmap.ISO8859_1.NewDecoder().String(s)
			return decoded
		}
		return s
	}
	if !strings.Contains(value, "=?") {
		return plain(value)
	}
	var result strings.Builder
	end := 0
	previousDecoded := false
	for _, match := range mimeWord.FindAllStringIndex(value, -1) {
		word := value[match[0]:match[1]]
		decoded, err := mimeDecoder.Decode(word)
		gap := value[end:match[0]]
		valid := err == nil && utf8.ValidString(decoded) && decoded != word
		if !previousDecoded || !valid || strings.Trim(gap, " \t") != "" {
			result.WriteString(plain(gap))
		}
		if valid {
			result.WriteString(decoded)
		} else {
			result.WriteString(plain(word))
		}
		previousDecoded = valid
		end = match[1]
	}
	result.WriteString(plain(value[end:]))
	return result.String()
}
