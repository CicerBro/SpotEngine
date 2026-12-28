package nntp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Group struct {
	Count int64
	First int64
	Last  int64
	Name  string
}

func (c *Conn) Group(ctx context.Context, group string) (Group, error) {
	command := "GROUP " + group
	if !visibleToken(group) || !validCommand(command) {
		return Group{}, errors.New("invalid NNTP group")
	}
	finish, err := c.start(ctx)
	if err != nil {
		return Group{}, err
	}
	defer finish()
	status, _, err := c.command(ctx, command, "GROUP")
	if err != nil {
		return Group{}, err
	}
	if status.code != 211 {
		return Group{}, c.unexpected(ctx, "GROUP", status, 0)
	}
	fields := strings.Fields(status.text)
	if len(fields) != 4 || !strings.EqualFold(fields[3], group) {
		return Group{}, c.unsafe(ctx, "GROUP", ErrProtocol)
	}
	count, countErr := articleNumber(fields[0])
	first, firstErr := articleNumber(fields[1])
	last, lastErr := articleNumber(fields[2])
	if countErr != nil || firstErr != nil || lastErr != nil ||
		(count > 0 && (first == 0 || last < first)) {
		return Group{}, c.unsafe(ctx, "GROUP", ErrProtocol)
	}
	return Group{Count: count, First: first, Last: last, Name: fields[3]}, nil
}

// Ping checks whether the server is responding without changing article state.
func (c *Conn) Ping(ctx context.Context) error {
	finish, err := c.start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	status, _, err := c.command(ctx, "DATE", "DATE")
	if err != nil {
		return err
	}
	if status.code != 111 {
		return c.unexpected(ctx, "DATE", status, 0)
	}
	if _, err := time.Parse("20060102150405", status.text); err != nil {
		return c.unsafe(ctx, "DATE", ErrProtocol)
	}
	return nil
}

func (c *Conn) XOver(ctx context.Context, first, last int64) ([][]byte, error) {
	return c.XOverPart(ctx, first, last, 1)
}

// XOverPart shares the overview buffer budget across concurrent ranges.
func (c *Conn) XOverPart(ctx context.Context, first, last int64, parts int) ([][]byte, error) {
	if first < 1 || last < first || parts < 1 {
		return nil, errors.New("invalid NNTP overview range")
	}
	finish, err := c.start(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	status, _, err := c.command(ctx, fmt.Sprintf("XOVER %d-%d", first, last), "XOVER")
	if err != nil {
		return nil, err
	}
	if status.code == 420 {
		return nil, nil
	}
	if status.code != 224 {
		return nil, c.unexpected(ctx, "XOVER", status, 0)
	}
	var lines [][]byte
	err = c.readText(ctx, "XOVER", status, c.cfg.Limits.OverviewBytes/parts, func(line []byte) error {
		if int64(len(lines)) >= last-first+1 {
			return fmt.Errorf("%w: more overview rows than requested articles", ErrProtocol)
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}

func (c *Conn) Head(ctx context.Context, messageID string) ([][]byte, error) {
	return c.head(ctx, HeadRequest{MessageID: messageID})
}

func (c *Conn) HeadNumber(ctx context.Context, article int64) ([][]byte, error) {
	return c.head(ctx, HeadRequest{Number: article})
}

func (c *Conn) head(ctx context.Context, request HeadRequest) ([][]byte, error) {
	target, err := prepareHead(request)
	if err != nil {
		return nil, err
	}
	finish, err := c.start(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	status, _, err := c.command(ctx, target.command, "HEAD")
	if err != nil {
		return nil, err
	}
	if status.code != 221 {
		return nil, c.unexpected(ctx, "HEAD", status, target.missingCode())
	}
	identity, lines, err := c.readHead(ctx, status)
	if err != nil {
		return nil, err
	}
	if !target.accepts(identity) {
		return nil, c.unsafe(ctx, "HEAD", fmt.Errorf("%w: reply identifies a different article", ErrProtocol))
	}
	return lines, nil
}

func (c *Conn) Body(ctx context.Context, messageID string) ([][]byte, error) {
	var lines [][]byte
	err := c.body(ctx, messageID, false, func(line []byte) error {
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}

// BodyEach delivers complete dot-unstuffed lines without CRLF. On a failed
// response, callers must discard any results accumulated by consume.
func (c *Conn) BodyEach(ctx context.Context, messageID string, consume func([]byte) error) error {
	if consume == nil {
		return errors.New("NNTP body consumer is required")
	}
	return c.body(ctx, messageID, true, consume)
}

func (c *Conn) body(ctx context.Context, messageID string, streaming bool, consume func([]byte) error) error {
	id, err := formattedMessageID(messageID)
	if err != nil {
		return err
	}
	finish, err := c.start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	status, deadline, err := c.command(ctx, "BODY "+id, "BODY")
	if err != nil {
		return err
	}
	if status.code != 222 {
		return c.unexpected(ctx, "BODY", status, 430)
	}
	identity, err := statusIdentity(status)
	if err != nil {
		return c.unsafe(ctx, "BODY", err)
	}
	if identity.messageID != "" && identity.messageID != id {
		return c.unsafe(ctx, "BODY", fmt.Errorf("%w: reply identifies a different article", ErrProtocol))
	}
	if streaming {
		consume = c.outsideReadBudget(ctx, deadline, consume)
	}
	return c.readText(ctx, "BODY", status, c.cfg.Limits.BodyBytes, consume)
}

func (c *Conn) textLines(ctx context.Context, operation string, status response, budget int) ([][]byte, error) {
	var lines [][]byte
	err := c.readText(ctx, operation, status, budget, func(line []byte) error {
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}

type articleIdentity struct {
	number    int64
	hasNumber bool
	messageID string
}

func statusIdentity(status response) (articleIdentity, error) {
	fields := strings.Fields(status.text)
	if len(fields) == 0 {
		return articleIdentity{}, nil
	}
	number, err := articleNumber(fields[0])
	if err != nil {
		if fields[0][0] >= '0' && fields[0][0] <= '9' {
			return articleIdentity{}, fmt.Errorf("%w: malformed article number", ErrProtocol)
		}
		// Some older servers return only descriptive text on success.
		return articleIdentity{}, nil
	}
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "<") {
		return articleIdentity{}, fmt.Errorf("%w: malformed article identity", ErrProtocol)
	}
	messageID, err := formattedMessageID(fields[1])
	if err != nil {
		return articleIdentity{}, fmt.Errorf("%w: malformed article identity", ErrProtocol)
	}
	return articleIdentity{number: number, hasNumber: true, messageID: messageID}, nil
}

func (c *Conn) readHead(ctx context.Context, status response) (articleIdentity, [][]byte, error) {
	identity, err := statusIdentity(status)
	if err != nil {
		return articleIdentity{}, nil, c.unsafe(ctx, "HEAD", err)
	}
	lines, err := c.textLines(ctx, "HEAD", status, c.cfg.Limits.HeaderBytes)
	if err != nil {
		return identity, nil, err
	}
	for _, line := range lines {
		const prefix = "Message-ID:"
		if len(line) < len(prefix) || !strings.EqualFold(string(line[:len(prefix)]), prefix) {
			continue
		}
		messageID, err := formattedMessageID(strings.TrimSpace(string(line[len(prefix):])))
		if err != nil || (identity.messageID != "" && identity.messageID != messageID) {
			err := fmt.Errorf("%w: inconsistent Message-ID in HEAD", ErrProtocol)
			return identity, nil, c.unsafe(ctx, "HEAD", err)
		}
		identity.messageID = messageID
	}
	return identity, lines, nil
}

func formattedMessageID(value string) (string, error) {
	if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		value = value[1 : len(value)-1]
	}
	if len(value) > 248 || !visibleToken(value) || strings.ContainsAny(value, "<>") {
		return "", errors.New("invalid NNTP message ID")
	}
	return "<" + value + ">", nil
}

func articleNumber(value string) (int64, error) {
	if len(value) == 0 || value[0] < '0' || value[0] > '9' {
		return 0, errors.New("invalid NNTP number")
	}
	return strconv.ParseInt(value, 10, 64)
}

func visibleToken(value string) bool {
	if value == "" {
		return false
	}
	for i := range len(value) {
		if value[i] < '!' || value[i] > '~' {
			return false
		}
	}
	return true
}
