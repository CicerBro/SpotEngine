package media

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/encoding/unicode"
)

const (
	MaxNZBSegments        = 128
	MaxNZBInputBytes      = 33_554_432
	MaxNZBCompressedBytes = 16_777_216
	MaxNZBBytes           = 67_108_864
)

func AssembleNZB(articles [][]byte) ([]byte, error) {
	return assembleNZB(articles, segmentLimits{MaxNZBSegments, MaxNZBInputBytes, MaxInputLines, MaxNZBBytes}, MaxNZBCompressedBytes)
}

func assembleNZB(articles [][]byte, limits segmentLimits, compressedLimit int) ([]byte, error) {
	if len(articles) > 0 && looksLikeXML(articles[0]) {
		if err := checkSegments(articles, limits); err != nil {
			return nil, err
		}
		raw := bytes.Join(articles, nil)
		if err := validateNZBReader(bytes.NewReader(raw), limits.decodedBytes); err == nil {
			return raw, nil
		} else if errors.Is(err, ErrLimit) {
			return nil, err
		}
	}

	data, unescaped, err := decodeSegments(articles, limits, true)
	if err != nil {
		return nil, err
	}
	xmlData, err := unpackNZB(data, compressedLimit, limits.decodedBytes)
	if err == nil || errors.Is(err, ErrLimit) || unescaped {
		return xmlData, err
	}

	// Some posts yEnc-wrap a separate layer of Spotnet escapes.
	legacy, err := unescapeSpotnet([][]byte{data}, limits.decodedBytes, false)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(data, legacy) {
		return nil, fmt.Errorf("%w: NZB XML or compression", ErrInvalid)
	}
	return unpackNZB(legacy, compressedLimit, limits.decodedBytes)
}

func unpackNZB(data []byte, compressedLimit, outputLimit int) ([]byte, error) {
	if looksLikeXML(data) {
		if err := validateNZBReader(bytes.NewReader(data), outputLimit); err == nil {
			return data, nil
		} else if errors.Is(err, ErrLimit) {
			return nil, err
		}
	}

	if len(data) <= compressedLimit {
		result, err := decompressNZB(data, outputLimit)
		if err == nil || errors.Is(err, ErrLimit) {
			return result, err
		}
	} else if hasWrappedCompression(data) {
		return nil, fmt.Errorf("%w: compressed NZB bytes", ErrLimit)
	}

	if len(data) > 0 && isBase64Byte(data[0]) {
		decoded, err := decodeBase64(data, compressedLimit)
		switch {
		case errors.Is(err, ErrLimit):
			return nil, err
		case err == nil && len(decoded) > 0:
			if looksLikeXML(decoded) {
				if err := validateNZBReader(bytes.NewReader(decoded), outputLimit); err == nil {
					return decoded, nil
				} else if errors.Is(err, ErrLimit) {
					return nil, err
				}
			}
			result, err := decompressNZB(decoded, outputLimit)
			if err == nil || errors.Is(err, ErrLimit) {
				return result, err
			}
		}
	}
	if len(data) > compressedLimit {
		return nil, fmt.Errorf("%w: compressed NZB bytes", ErrLimit)
	}
	return nil, fmt.Errorf("%w: NZB XML or compression", ErrInvalid)
}

func isBase64Byte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' || value == '+' || value == '/'
}

func hasWrappedCompression(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0x1f, 0x8b}) || bytes.HasPrefix(data, []byte("BZh")) ||
		isZlibHeader(data)
}

func isZlibHeader(data []byte) bool {
	return len(data) >= 2 && data[0]&0x0f == 8 && data[0]>>4 <= 7 &&
		(uint16(data[0])<<8|uint16(data[1]))%31 == 0
}

func decompressNZB(data []byte, maximum int) ([]byte, error) {
	// Some legacy posters prepend a short application header before compression.
	for offset := 0; offset < min(21, len(data)); offset++ {
		payload := data[offset:]
		source := bytes.NewReader(payload)
		var reader io.ReadCloser
		var err error
		wrapped := true
		switch {
		case bytes.HasPrefix(payload, []byte{0x1f, 0x8b}):
			reader, err = gzip.NewReader(source)
			if err == nil {
				reader.(*gzip.Reader).Multistream(false)
			}
		case bytes.HasPrefix(payload, []byte("BZh")):
			reader = io.NopCloser(bzip2.NewReader(source))
		case isZlibHeader(payload):
			reader, err = zlib.NewReader(source)
		default:
			wrapped = false
			reader = flate.NewReader(source)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: malformed compressed NZB header", ErrInvalid)
		}

		var result bytes.Buffer
		err = validateNZBReader(io.TeeReader(reader, &result), maximum)
		closeErr := reader.Close()
		if errors.Is(err, ErrLimit) {
			return nil, err
		}
		if err == nil && closeErr == nil && source.Len() == 0 {
			return result.Bytes(), nil
		}
		if wrapped {
			return nil, fmt.Errorf("%w: malformed compressed NZB frame", ErrInvalid)
		}
	}
	return nil, fmt.Errorf("%w: malformed compressed NZB", ErrInvalid)
}

func looksLikeXML(data []byte) bool {
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		return true
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	data = bytes.TrimLeft(data, " \t\r\n")
	return len(data) > 0 && data[0] == '<'
}

func ValidateNZB(data []byte) error {
	return ValidateNZBReader(bytes.NewReader(data))
}

func ValidateNZBReader(reader io.Reader) error {
	return validateNZBReader(reader, MaxNZBBytes)
}

var nzbDoctype = regexp.MustCompile(`^DOCTYPE[ \t\r\n]+nzb[ \t\r\n]+PUBLIC[ \t\r\n]+["']-//newzBin//DTD NZB 1\.0//EN["'][ \t\r\n]+["']http://www\.newzbin\.com/DTD/nzb/nzb-1\.0\.dtd["'][ \t\r\n]*$`)

func validateNZBReader(reader io.Reader, maximum int) error {
	chunk := &io.LimitedReader{R: reader, N: int64(maximum) + 1}
	buffer := bufio.NewReader(chunk)
	xmlInput := buffer
	utf16BOM := false
	prefix, _ := buffer.Peek(3)
	switch {
	case bytes.Equal(prefix, []byte("\xef\xbb\xbf")):
		_, _ = buffer.Discard(3)
	case bytes.HasPrefix(prefix, []byte{0xff, 0xfe}) || bytes.HasPrefix(prefix, []byte{0xfe, 0xff}):
		utf16BOM = true
		decoded := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder().Reader(buffer)
		xmlInput = bufio.NewReader(decoded)
	}
	err := validateNZBTokens(xmlInput, utf16BOM)
	if chunk.N == 0 && buffer.Buffered() == 0 {
		return fmt.Errorf("%w: expanded NZB bytes", ErrLimit)
	}
	return err
}

func validateNZBTokens(reader *bufio.Reader, utf16BOM bool) error {
	for {
		first, err := reader.ReadByte()
		if err != nil {
			return fmt.Errorf("%w: no NZB root", ErrInvalid)
		}
		if first == '<' {
			_ = reader.UnreadByte()
			break
		}
		if !xmlSpace(first) {
			return fmt.Errorf("%w: data before the NZB root", ErrInvalid)
		}
	}

	decoder := xml.NewDecoder(reader)
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		if utf16BOM {
			switch strings.ToLower(label) {
			case "utf-16", "utf-16be", "utf-16le":
				return input, nil
			default:
				return nil, errors.New("NZB encoding conflicts with UTF-16 BOM")
			}
		}
		encoding, err := ianaindex.IANA.Encoding(label)
		if err != nil || encoding == nil {
			return nil, errors.New("unsupported NZB character encoding")
		}
		return encoding.NewDecoder().Reader(input), nil
	}
	depth := 0
	hasRoot, hasDoctype, firstToken := false, false, true
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			if hasRoot && depth == 0 {
				return nil
			}
			return fmt.Errorf("%w: missing NZB root", ErrInvalid)
		}
		if err != nil {
			return fmt.Errorf("%w: malformed NZB XML", ErrInvalid)
		}

		switch current := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if hasRoot || current.Name.Local != "nzb" ||
					(current.Name.Space != "" && current.Name.Space != "http://www.newzbin.com/DTD/2003/nzb") {
					return fmt.Errorf("%w: unexpected NZB root", ErrInvalid)
				}
				hasRoot = true
			}
			depth++
			if depth > 128 {
				return fmt.Errorf("%w: NZB XML depth", ErrLimit)
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 {
				for _, value := range current {
					if !xmlSpace(value) {
						return fmt.Errorf("%w: data outside the NZB root", ErrInvalid)
					}
				}
			}
		case xml.Directive:
			if hasRoot || hasDoctype || !nzbDoctype.Match(current) {
				return fmt.Errorf("%w: unsupported NZB directive", ErrInvalid)
			}
			hasDoctype = true
		case xml.ProcInst:
			if !firstToken || current.Target != "xml" {
				return fmt.Errorf("%w: unsupported NZB processing instruction", ErrInvalid)
			}
		}
		firstToken = false
	}
}

func xmlSpace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\r' || value == '\n'
}

func readBounded(reader io.Reader, maximum int) ([]byte, error) {
	result, err := io.ReadAll(io.LimitReader(reader, int64(maximum)+1))
	if len(result) > maximum {
		return nil, ErrLimit
	}
	return result, err
}
