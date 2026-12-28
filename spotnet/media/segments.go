package media

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"iter"
	"slices"
	"strconv"
	"strings"
)

const MaxInputLines = 100_000

var (
	ErrLimit   = errors.New("media payload exceeds limit")
	ErrInvalid = errors.New("invalid media payload")
)

type segmentLimits struct {
	count, inputBytes, lines, decodedBytes int
}

type encoding int

const (
	spotnetEncoding encoding = iota
	yencEncoding
	mimeBase64
	uuBase64
	uuEncoding
)

type part struct {
	number        int
	total         int
	data          []byte
	wholeChecksum string
	wholeSize     int
}

func checkSegments(articles [][]byte, limits segmentLimits) error {
	if len(articles) == 0 {
		return fmt.Errorf("%w: no article bodies", ErrInvalid)
	}
	if len(articles) > limits.count {
		return fmt.Errorf("%w: segment count", ErrLimit)
	}

	remainingBytes, remainingLines := limits.inputBytes, limits.lines
	for _, article := range articles {
		if len(article) == 0 {
			return fmt.Errorf("%w: empty article body", ErrInvalid)
		}
		if len(article) > remainingBytes {
			return fmt.Errorf("%w: encoded bytes", ErrLimit)
		}
		remainingBytes -= len(article)

		for range articleLines(article) {
			if remainingLines == 0 {
				return fmt.Errorf("%w: encoded line count", ErrLimit)
			}
			remainingLines--
		}
	}
	return nil
}

func articleLines(article []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for len(article) > 0 {
			end := bytes.IndexAny(article, "\r\n")
			if end == -1 {
				yield(article)
				return
			}
			if !yield(article[:end]) {
				return
			}
			next := end + 1
			if article[end] == '\r' && next < len(article) && article[next] == '\n' {
				next++
			}
			article = article[next:]
		}
	}
}

func detectEncoding(article []byte) encoding {
	for line := range articleLines(article) {
		switch {
		case bytes.HasPrefix(line, []byte("=ybegin ")):
			return yencEncoding
		case bytes.HasPrefix(line, []byte("begin-base64 ")):
			return uuBase64
		case len(line) >= len("Content-Transfer-Encoding:") &&
			bytes.EqualFold(line[:len("Content-Transfer-Encoding:")], []byte("Content-Transfer-Encoding:")) &&
			bytes.EqualFold(bytes.TrimSpace(line[len("Content-Transfer-Encoding:"):]), []byte("base64")):
			return mimeBase64
		case bytes.HasPrefix(line, []byte("begin ")) && len(line) > 10 && line[9] == ' ':
			if _, err := strconv.ParseUint(string(line[6:9]), 8, 9); err == nil {
				return uuEncoding
			}
		}
	}
	return spotnetEncoding
}

func decodeSegments(articles [][]byte, limits segmentLimits, tolerateTrailingYEncEscape bool) ([]byte, bool, error) {
	if err := checkSegments(articles, limits); err != nil {
		return nil, false, err
	}

	formats := make([]encoding, len(articles))
	allSpotnet := true
	for i, article := range articles {
		formats[i] = detectEncoding(article)
		allSpotnet = allSpotnet && formats[i] == spotnetEncoding
	}
	if allSpotnet {
		data, err := unescapeSpotnet(articles, limits.decodedBytes, true)
		if err == nil && len(data) == 0 {
			return nil, false, fmt.Errorf("%w: empty decoded media", ErrInvalid)
		}
		return data, true, err
	}

	parts := make([]part, 0, len(articles))
	remaining := limits.decodedBytes
	for i, article := range articles {
		decoded := part{number: i + 1}
		var err error
		switch formats[i] {
		case yencEncoding:
			decoded, err = decodeYEnc(article, i+1, remaining, tolerateTrailingYEncEscape)
		case mimeBase64, uuBase64:
			decoded.data, err = decodeBase64Article(article, remaining, formats[i])
		case uuEncoding:
			decoded.data, err = decodeUU(article, remaining)
		default:
			decoded.data, err = unescapeSpotnet([][]byte{article}, remaining, true)
		}
		if err != nil {
			return nil, false, fmt.Errorf("segment %d: %w", i+1, err)
		}
		if len(decoded.data) == 0 {
			return nil, false, fmt.Errorf("%w: empty decoded segment %d", ErrInvalid, i+1)
		}
		remaining -= len(decoded.data)
		parts = append(parts, decoded)
	}

	slices.SortFunc(parts, func(a, b part) int { return a.number - b.number })
	decodedSize := limits.decodedBytes - remaining
	data := make([]byte, 0, decodedSize)
	var checksum string
	for i, part := range parts {
		if part.number != i+1 || (part.total != 0 && (part.total != len(parts) || part.wholeSize != decodedSize)) {
			return nil, false, fmt.Errorf("%w: missing or duplicate multipart segment", ErrInvalid)
		}
		if part.wholeChecksum != "" {
			if checksum != "" && !strings.EqualFold(checksum, part.wholeChecksum) {
				return nil, false, fmt.Errorf("%w: conflicting yEnc checksums", ErrInvalid)
			}
			checksum = part.wholeChecksum
		}
		data = append(data, part.data...)
	}
	if checksum != "" && !matchesYEncChecksum(data, checksum) {
		return nil, false, fmt.Errorf("%w: yEnc multipart checksum", ErrInvalid)
	}
	return data, false, nil
}

func unescapeSpotnet(articles [][]byte, maxBytes int, unfold bool) ([]byte, error) {
	initialCapacity := 0
	if len(articles) > 0 {
		initialCapacity = min(len(articles[0]), maxBytes)
	}
	data := make([]byte, 0, initialCapacity)
	pendingEscape := false
	for _, article := range articles {
		for _, value := range article {
			if unfold && (value == '\r' || value == '\n') {
				continue
			}
			if pendingEscape {
				pendingEscape = false
				switch value {
				case 'A', 'B', 'C', 'D':
					if len(data) == maxBytes {
						return nil, fmt.Errorf("%w: decoded bytes", ErrLimit)
					}
					data = append(data, "\x00\r\n="[value-'A'])
					continue
				}
				if len(data) == maxBytes {
					return nil, fmt.Errorf("%w: decoded bytes", ErrLimit)
				}
				data = append(data, '=')
			}

			if value == '=' {
				pendingEscape = true
				continue
			}
			if len(data) == maxBytes {
				return nil, fmt.Errorf("%w: decoded bytes", ErrLimit)
			}
			data = append(data, value)
		}
	}
	if pendingEscape {
		if len(data) == maxBytes {
			return nil, fmt.Errorf("%w: decoded bytes", ErrLimit)
		}
		data = append(data, '=')
	}
	return data, nil
}

func decodeYEnc(article []byte, number, maxBytes int, tolerateTrailingEscape bool) (part, error) {
	decoded := part{number: number}
	var begin, rangeHeader, end map[string]string
	for line := range articleLines(article) {
		switch {
		case begin == nil:
			if !bytes.HasPrefix(line, []byte("=ybegin ")) {
				continue
			}
			begin = yencProperties(line)
			decoded.data = make([]byte, 0, min(len(article), maxBytes))
		case bytes.HasPrefix(line, []byte("=ypart ")):
			if rangeHeader != nil || len(decoded.data) != 0 {
				return part{}, fmt.Errorf("%w: misplaced yEnc part marker", ErrInvalid)
			}
			rangeHeader = yencProperties(line)
		case bytes.HasPrefix(line, []byte("=yend ")):
			end = yencProperties(line)
		default:
			var err error
			decoded.data, err = decodeYEncLine(decoded.data, line, maxBytes, tolerateTrailingEscape)
			if err != nil {
				return part{}, err
			}
		}
		if end != nil {
			break
		}
	}

	if begin == nil || end == nil {
		return part{}, fmt.Errorf("%w: missing yEnc marker", ErrInvalid)
	}
	if _, hasPart := begin["part"]; hasPart {
		var err error
		decoded.number, err = positiveProperty(begin, "part")
		if err != nil {
			return part{}, err
		}
	}
	if _, hasTotal := begin["total"]; hasTotal {
		var err error
		decoded.total, err = positiveProperty(begin, "total")
		if err != nil {
			return part{}, err
		}
	}
	if err := validateYEncPart(&decoded, begin, rangeHeader, end); err != nil {
		return part{}, err
	}
	return decoded, nil
}

func decodeYEncLine(data, line []byte, maxBytes int, tolerateTrailingEscape bool) ([]byte, error) {
	for index := 0; index < len(line); index++ {
		value := line[index]
		if value == '=' {
			index++
			if index == len(line) {
				if tolerateTrailingEscape {
					break
				}
				return nil, fmt.Errorf("%w: incomplete yEnc escape", ErrInvalid)
			}
			value = line[index] - 64
		}
		if len(data) == maxBytes {
			return nil, fmt.Errorf("%w: yEnc decoded bytes", ErrLimit)
		}
		data = append(data, value-42)
	}
	return data, nil
}

func validateYEncPart(decoded *part, begin, rangeHeader, end map[string]string) error {
	declaredSize, err := positiveProperty(end, "size")
	if err != nil || len(decoded.data) != declaredSize {
		return fmt.Errorf("%w: yEnc end size", ErrInvalid)
	}
	if _, exists := end["part"]; exists {
		endPart, err := positiveProperty(end, "part")
		if err != nil || decoded.number != endPart {
			return fmt.Errorf("%w: yEnc end part", ErrInvalid)
		}
	}
	wholeSize, err := positiveProperty(begin, "size")
	if err != nil {
		return err
	}
	decoded.wholeSize = wholeSize
	if rangeHeader != nil {
		first, firstErr := positiveProperty(rangeHeader, "begin")
		last, lastErr := positiveProperty(rangeHeader, "end")
		if firstErr != nil || lastErr != nil || last < first || last > wholeSize || last-first+1 != declaredSize {
			return fmt.Errorf("%w: yEnc part range", ErrInvalid)
		}
	} else if begin["part"] == "" && wholeSize != declaredSize {
		return fmt.Errorf("%w: yEnc begin size", ErrInvalid)
	}

	partChecksum := end["pcrc32"]
	if rangeHeader == nil && begin["part"] == "" {
		if partChecksum == "" {
			partChecksum = end["crc32"]
		}
	} else {
		decoded.wholeChecksum = end["crc32"]
	}
	if partChecksum != "" && !matchesYEncChecksum(decoded.data, partChecksum) {
		return fmt.Errorf("%w: yEnc part checksum", ErrInvalid)
	}
	return nil
}

func matchesYEncChecksum(data []byte, expected string) bool {
	checksum, err := strconv.ParseUint(expected, 16, 32)
	return len(expected) == 8 && err == nil && uint32(checksum) == crc32.ChecksumIEEE(data)
}

func yencProperties(line []byte) map[string]string {
	properties := make(map[string]string)
	_, fields, _ := bytes.Cut(line, []byte{' '})
	for field := range strings.FieldsSeq(string(fields)) {
		key, value, ok := strings.Cut(field, "=")
		if ok {
			if key == "name" {
				break
			}
			properties[key] = value
		}
	}
	return properties
}

func positiveProperty(properties map[string]string, key string) (int, error) {
	value, err := strconv.Atoi(properties[key])
	if err != nil || value < 1 {
		return 0, fmt.Errorf("%w: yEnc %s", ErrInvalid, key)
	}
	return value, nil
}

func decodeBase64Article(article []byte, maxBytes int, format encoding) ([]byte, error) {
	var body []byte
	collecting, ended := false, false
	for line := range articleLines(article) {
		if !collecting {
			switch format {
			case mimeBase64:
				header, value, found := bytes.Cut(line, []byte{':'})
				collecting = found && bytes.EqualFold(header, []byte("Content-Transfer-Encoding")) &&
					bytes.EqualFold(bytes.TrimSpace(value), []byte("base64"))
			case uuBase64:
				collecting = bytes.HasPrefix(line, []byte("begin-base64 "))
			}
			continue
		}

		line = bytes.TrimSpace(line)
		if format == uuBase64 && bytes.Equal(line, []byte("====")) {
			ended = true
			break
		}
		if format == mimeBase64 && bytes.HasPrefix(line, []byte("--")) {
			break
		}
		if format == mimeBase64 && len(body) == 0 && bytes.ContainsRune(line, ':') {
			continue
		}
		body = append(body, line...)
	}
	if !collecting || (format == uuBase64 && !ended) {
		return nil, fmt.Errorf("%w: missing base64 marker", ErrInvalid)
	}
	return decodeBase64(body, maxBytes)
}

func decodeBase64(body []byte, maxBytes int) ([]byte, error) {
	symbols := make([]byte, 0, min(len(body), (maxBytes+2)/3*4+4))
	for _, value := range body {
		switch value {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			if len(symbols) == cap(symbols) {
				return nil, fmt.Errorf("%w: base64 decoded bytes", ErrLimit)
			}
			symbols = append(symbols, value)
		}
	}

	decoder := base64.StdEncoding.Strict()
	if !bytes.ContainsRune(symbols, '=') {
		decoder = base64.RawStdEncoding.Strict()
	}
	data, err := readBounded(base64.NewDecoder(decoder, bytes.NewReader(symbols)), maxBytes)
	if err != nil && !errors.Is(err, ErrLimit) {
		return nil, fmt.Errorf("%w: malformed base64", ErrInvalid)
	}
	return data, err
}

func decodeUU(article []byte, maxBytes int) ([]byte, error) {
	data := make([]byte, 0, min(len(article), maxBytes))
	collecting, terminated := false, false
	for line := range articleLines(article) {
		switch {
		case !collecting:
			collecting = bytes.HasPrefix(line, []byte("begin "))
		case bytes.Equal(line, []byte("end")):
			return data, nil
		case len(line) == 0:
			continue
		case terminated:
			return nil, fmt.Errorf("%w: data after uuencoding terminator", ErrInvalid)
		default:
			length := int((line[0] - ' ') & 63)
			if length == 0 && (line[0] == ' ' || line[0] == '`') {
				terminated = true
				continue
			}
			if line[0] < ' ' || line[0] > '`' || length > 45 || len(line) != 1+(length+2)/3*4 {
				return nil, fmt.Errorf("%w: malformed uuencoded line", ErrInvalid)
			}
			if length > maxBytes-len(data) {
				return nil, fmt.Errorf("%w: uuencoded decoded bytes", ErrLimit)
			}
			for index := 1; index < len(line); index += 4 {
				var values [4]byte
				for i, char := range line[index : index+4] {
					if char < ' ' || char > '`' {
						return nil, fmt.Errorf("%w: malformed uuencoded byte", ErrInvalid)
					}
					values[i] = (char - ' ') & 63
				}
				block := [3]byte{
					values[0]<<2 | values[1]>>4,
					values[1]<<4 | values[2]>>2,
					values[2]<<6 | values[3],
				}
				produced := min(3, length)
				data = append(data, block[:produced]...)
				length -= produced
			}
		}
	}
	return nil, fmt.Errorf("%w: missing uuencoding end marker", ErrInvalid)
}
