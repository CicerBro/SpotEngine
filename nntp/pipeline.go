package nntp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// HeadRequest selects by article number when Number is positive. MessageID
// may also be supplied to verify the identity returned for that number.
type HeadRequest struct {
	Number    int64
	MessageID string
}

type HeadResult struct {
	Request HeadRequest
	Lines   [][]byte
	Err     error
}

type headTarget struct {
	number    int64
	messageID string
	command   string
}

func prepareHead(request HeadRequest) (headTarget, error) {
	target := headTarget{number: request.Number}
	if request.Number < 0 || (request.Number == 0 && request.MessageID == "") {
		return headTarget{}, errors.New("invalid NNTP HEAD target")
	}
	if request.MessageID != "" {
		id, err := formattedMessageID(request.MessageID)
		if err != nil {
			return headTarget{}, err
		}
		target.messageID = id
	}
	target.command = "HEAD " + target.messageID
	if target.number > 0 {
		target.command = "HEAD " + strconv.FormatInt(target.number, 10)
	}
	return target, nil
}

func (t headTarget) missingCode() int {
	if t.number > 0 {
		return 423
	}
	return 430
}

func (t headTarget) accepts(identity articleIdentity) bool {
	return (t.number == 0 || !identity.hasNumber || t.number == identity.number) &&
		(t.messageID == "" || identity.messageID == "" || t.messageID == identity.messageID)
}

func (t headTarget) identifies(identity articleIdentity) bool {
	return t.accepts(identity) &&
		((t.number > 0 && identity.hasNumber) || (t.messageID != "" && identity.messageID != ""))
}

// HeadBatch always returns one result per input, in input order. On a
// connection error, fully resolved results remain valid and the rest carry
// ErrUnresolved. A timeout is attached to an individual result only when the
// interrupted reply can be associated with that request.
func (c *Conn) HeadBatch(ctx context.Context, requests []HeadRequest) ([]HeadResult, error) {
	return c.HeadBatchUntil(ctx, requests, nil)
}

// HeadBatchUntil finishes reading the current window when stop closes.
// Canceling ctx still interrupts I/O immediately.
func (c *Conn) HeadBatchUntil(ctx context.Context, requests []HeadRequest, stop <-chan struct{}) ([]HeadResult, error) {
	results := make([]HeadResult, len(requests))
	for i, request := range requests {
		results[i] = HeadResult{Request: request, Err: ErrUnresolved}
	}
	if len(requests) == 0 {
		return results, nil
	}
	targets := make([]headTarget, len(requests))
	for i, request := range requests {
		target, err := prepareHead(request)
		if err != nil {
			return results, err
		}
		if c.cfg.Pipeline && len(target.command)+2 > c.cfg.Limits.PipelineBytes {
			return results, fmt.Errorf("%w: queued HEAD command bytes", ErrLimit)
		}
		targets[i] = target
	}
	finish, err := c.start(ctx)
	if err != nil {
		return results, err
	}
	defer finish()

	depth := 1
	if c.cfg.Pipeline {
		depth = c.cfg.Limits.PipelineDepth
	}
	for first := 0; first < len(targets); {
		var commands strings.Builder
		last := first
		for last < len(targets) && last-first < depth {
			command := targets[last].command
			if c.cfg.Pipeline && len(command)+2 > c.cfg.Limits.PipelineBytes-commands.Len() {
				break
			}
			commands.WriteString(command)
			commands.WriteString("\r\n")
			last++
		}
		select {
		case <-stop:
			return results, context.Canceled
		default:
		}
		if err := c.send(ctx, "HEAD", commands.String()); err != nil {
			return results, err
		}
		if err := c.readHeadWindow(ctx, targets[first:last], results[first:last]); err != nil {
			return results, err
		}
		first = last
	}
	return results, nil
}

func (c *Conn) readHeadWindow(ctx context.Context, targets []headTarget, results []HeadResult) error {
	missing := make(map[int]int, 2)
	remaining := make(map[int]int, 2)
	for _, target := range targets {
		remaining[target.missingCode()]++
	}
	for range targets {
		status, _, err := c.receive(ctx, "HEAD")
		if err != nil {
			recordTimeout(targets, results, articleIdentity{}, err)
			return err
		}
		code := status.code
		switch code {
		case 221:
			identity, lines, err := c.readHead(ctx, status)
			if err != nil {
				recordTimeout(targets, results, identity, err)
				return err
			}
			match := matchTarget(targets, results, identity)
			if match < 0 {
				return c.unsafe(ctx, "HEAD", fmt.Errorf("%w: cannot match reply to request", ErrProtocol))
			}
			results[match].Lines = lines
			results[match].Err = nil
			code = targets[match].missingCode()
			remaining[code]--
		case 423, 430:
			missing[code]++
		default:
			return c.unsafe(ctx, "HEAD", status.failure("HEAD", 0))
		}
		if missing[code] > remaining[code] {
			return c.unsafe(ctx, "HEAD", fmt.Errorf("%w: missing status does not match pending requests", ErrProtocol))
		}
	}

	// Missing responses have no identity. Match them only when the identified
	// replies and the remaining status counts account for the entire window.
	for i := range results {
		if results[i].Err == ErrUnresolved {
			code := targets[i].missingCode()
			results[i].Err = &StatusError{Operation: "HEAD", Code: code, reason: ErrMissing}
		}
	}
	return nil
}

func matchTarget(targets []headTarget, results []HeadResult, identity articleIdentity) int {
	match := -1
	for i, target := range targets {
		if results[i].Err != ErrUnresolved {
			continue
		}
		if target.identifies(identity) {
			if match >= 0 && targets[match] != target {
				return -1
			}
			if match < 0 {
				match = i
			}
		}
	}
	if match < 0 && len(targets) == 1 && results[0].Err == ErrUnresolved && targets[0].accepts(identity) {
		return 0
	}
	return match
}

func recordTimeout(targets []headTarget, results []HeadResult, identity articleIdentity, err error) {
	if !errors.Is(err, ErrTimeout) {
		return
	}
	match := matchTarget(targets, results, identity)
	if match < 0 && identity == (articleIdentity{}) {
		for i, result := range results {
			if result.Err == ErrUnresolved {
				if match >= 0 {
					return
				}
				match = i
			}
		}
	}
	if match >= 0 {
		results[match].Err = fmt.Errorf("%w: %w", ErrUnresolved, err)
	}
}
