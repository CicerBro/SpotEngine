package nntp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type response struct {
	code int
	text string
}

func readStatus(reader *bufio.Reader, budget int) (response, error) {
	const maxContinuations = 32
	var continuationCode int
	for range maxContinuations + 1 {
		if budget < 5 {
			return response{}, fmt.Errorf("%w: status bytes", ErrLimit)
		}
		line, err := readLine(reader, budget)
		if err != nil {
			return response{}, err
		}
		budget -= len(line) + 2
		if len(line) < 3 || line[0] < '1' || line[0] > '5' ||
			line[1] < '0' || line[1] > '9' || line[2] < '0' || line[2] > '9' ||
			bytes.ContainsAny(line, "\r\x00") {
			return response{}, fmt.Errorf("%w: malformed status", ErrProtocol)
		}
		code, _ := strconv.Atoi(string(line[:3]))
		if continuationCode != 0 && code != continuationCode {
			return response{}, fmt.Errorf("%w: status continuation changed code", ErrProtocol)
		}
		if len(line) == 3 {
			return response{code: code}, nil
		}
		switch line[3] {
		case ' ':
			return response{code: code, text: string(line[4:])}, nil
		case '-':
			continuationCode = code
		default:
			return response{}, fmt.Errorf("%w: malformed status separator", ErrProtocol)
		}
	}
	return response{}, fmt.Errorf("%w: status continuations", ErrLimit)
}

func (s response) failure(operation string, missing int) error {
	var reason error
	if missing != 0 && s.code == missing {
		reason = ErrMissing
	} else if s.code >= 400 && quotaMessage(s.text) {
		reason = ErrQuota
	}
	return &StatusError{Operation: operation, Code: s.code, reason: reason}
}

func quotaMessage(text string) bool {
	text = strings.ToLower(text)
	if !strings.Contains(text, "connection") {
		return false
	}
	for _, marker := range []string{"too many", "limit", "maximum", "max ", "quota", "exceed"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (c *Conn) unexpected(ctx context.Context, operation string, status response, missing int) error {
	err := status.failure(operation, missing)
	if status.code <= 400 || errors.Is(err, ErrQuota) ||
		((status.code == 423 || status.code == 430) && status.code != missing) {
		return c.unsafe(ctx, operation, err)
	}
	return err
}

// The fixed read-ahead buffer may contain later replies. Each fragment is
// checked against the current frame budget before being retained separately.
func readLine(reader *bufio.Reader, budget int) ([]byte, error) {
	return readPayloadLine(reader, budget, false)
}

func readPayloadLine(reader *bufio.Reader, budget int, framedEOF bool) ([]byte, error) {
	var line []byte
	for {
		if reader.Buffered() == 0 {
			if _, err := reader.Peek(1); err != nil {
				if err == io.EOF && len(line) > 0 {
					if framedEOF {
						return line, nil
					}
					err = io.ErrUnexpectedEOF
				}
				return nil, err
			}
		}
		remaining := budget - len(line)
		read := min(reader.Buffered(), remaining)
		fragment, _ := reader.Peek(read)
		newline := bytes.IndexByte(fragment, '\n')
		if newline < 0 && read == remaining && (!framedEOF || reader.Buffered() > remaining) {
			return nil, fmt.Errorf("%w: line or cumulative bytes", ErrLimit)
		}
		if newline >= 0 {
			read = newline + 1
		}
		line = append(line, fragment[:read]...)
		_, _ = reader.Discard(read)
		if newline >= 0 {
			if len(line) < 2 || line[len(line)-2] != '\r' {
				return nil, fmt.Errorf("%w: line missing CRLF", ErrProtocol)
			}
			return line[:len(line)-2], nil
		}
	}
}

func (c *Conn) readText(ctx context.Context, operation string, status response, budget int, consume func([]byte) error) error {
	deliver := func(line []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return consume(line)
	}

	for _, field := range strings.Fields(status.text) {
		codec, compressed := strings.CutPrefix(strings.ToUpper(strings.Trim(field, "[](),;")), "COMPRESS=")
		if compressed {
			if !c.compression || codec != "GZIP" {
				return c.unsafe(ctx, operation, fmt.Errorf("%w: unexpected compression", ErrProtocol))
			}
			if err := c.readCompressedText(budget, deliver); err != nil {
				return c.unsafe(ctx, operation, err)
			}
			return nil
		}
	}
	if err := readDotText(c.reader, c.cfg.Limits, budget, deliver); err != nil {
		return c.unsafe(ctx, operation, err)
	}
	return nil
}

func (c *Conn) outsideReadBudget(ctx context.Context, deadline time.Time, consume func([]byte) error) func([]byte) error {
	return func(line []byte) error {
		start := time.Now()
		if err := consume(line); err != nil {
			return consumerError{err}
		}
		deadline = deadline.Add(time.Since(start))
		return networkDeadline(ctx, deadline, c.socket.SetReadDeadline)
	}
}

func readDotText(reader *bufio.Reader, limits Limits, budget int, consume func([]byte) error) error {
	for lines := 0; ; lines++ {
		lineBudget := min(limits.LineBytes, budget)
		if lines >= limits.ResponseLines {
			lineBudget = 0
		}
		line, err := readLine(reader, max(3, lineBudget))
		if err != nil {
			return err
		}
		if bytes.Equal(line, []byte(".")) {
			return nil
		}
		wireBytes := len(line) + 2
		if wireBytes > lineBudget {
			return fmt.Errorf("%w: multiline data", ErrLimit)
		}
		budget -= wireBytes
		if len(line) != 0 && line[0] == '.' {
			if len(line) < 2 || line[1] != '.' {
				return fmt.Errorf("%w: unescaped dot line", ErrProtocol)
			}
			line = line[1:]
		}
		if err := consume(line); err != nil {
			return err
		}
	}
}

// Stopping at the codec's EOF avoids searching compressed bytes for a dot.
// The codec receives an io.ByteReader, so it leaves the marker and next reply
// in the original bufio.Reader.
func (c *Conn) readCompressedText(budget int, consume func([]byte) error) error {
	input := &compressedInput{reader: c.reader, left: c.cfg.Limits.CompressedBytes}
	signature, err := input.peek(2)
	if err != nil {
		return err
	}
	var decoder io.ReadCloser
	if signature[0] == 0x1f && signature[1] == 0x8b {
		gzipReader, err := gzip.NewReader(input)
		if err != nil {
			return codecError(err)
		}
		gzipReader.Multistream(false)
		decoder = gzipReader
	} else {
		decoder, err = zlib.NewReader(input)
		if err != nil {
			return codecError(err)
		}
	}
	defer decoder.Close()

	expanded := &boundedExpansion{reader: decoder, left: budget}
	reader := bufio.NewReaderSize(expanded, bufferSize)
	for lines := 0; ; lines++ {
		lineBudget := c.cfg.Limits.LineBytes
		if lines >= c.cfg.Limits.ResponseLines {
			lineBudget = 0
		}
		line, err := readPayloadLine(reader, lineBudget, true)
		if err == io.EOF {
			break
		}
		if err != nil {
			return codecError(err)
		}
		if bytes.HasPrefix(line, []byte("..")) {
			line = line[1:]
		}
		if err := consume(line); err != nil {
			return err
		}
	}
	marker, err := readLine(c.reader, 3)
	if err == nil && len(marker) == 0 {
		marker, err = readLine(c.reader, 3)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(marker, []byte(".")) {
		return fmt.Errorf("%w: missing compressed frame terminator", ErrProtocol)
	}
	return nil
}

type compressedInput struct {
	reader *bufio.Reader
	left   int
}

func (r *compressedInput) peek(count int) ([]byte, error) {
	if count > r.left {
		return nil, fmt.Errorf("%w: compressed input", ErrLimit)
	}
	return r.reader.Peek(count)
}

func (r *compressedInput) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.left == 0 {
		return 0, fmt.Errorf("%w: compressed input", ErrLimit)
	}
	n, err := r.reader.Read(p[:min(len(p), r.left)])
	r.left -= n
	return n, err
}

func (r *compressedInput) ReadByte() (byte, error) {
	if r.left == 0 {
		return 0, fmt.Errorf("%w: compressed input", ErrLimit)
	}
	b, err := r.reader.ReadByte()
	if err == nil {
		r.left--
	}
	return b, err
}

type boundedExpansion struct {
	reader io.Reader
	left   int
}

func (r *boundedExpansion) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.left > 0 {
		n, err := r.reader.Read(p[:min(len(p), r.left)])
		r.left -= n
		return n, err
	}
	var extra [1]byte
	n, err := r.reader.Read(extra[:])
	if n != 0 {
		return 0, fmt.Errorf("%w: expanded output", ErrLimit)
	}
	return 0, err
}

func codecError(err error) error {
	return fmt.Errorf("%w: compressed reply: %w", ErrProtocol, err)
}
