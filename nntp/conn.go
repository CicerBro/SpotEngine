// Package nntp implements the NNTP wire protocol for a single connection.
package nntp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"
)

var (
	ErrClosed       = errors.New("NNTP connection closed")
	ErrLimit        = errors.New("NNTP limit exceeded")
	ErrMissing      = errors.New("NNTP article missing")
	ErrProtocol     = errors.New("invalid NNTP reply")
	ErrQuota        = errors.New("NNTP provider connection quota reached")
	ErrTimeout      = errors.New("NNTP network operation timed out")
	ErrLoginTimeout = fmt.Errorf("%w during login", ErrTimeout)
	ErrUnresolved   = errors.New("NNTP HEAD outcome unresolved")
)

const (
	DefaultPipelineDepth = 10
	DefaultPipelineBytes = 2048
	maxCommandBytes      = 512
	bufferSize           = 4096
)

// Limits applies byte bounds to data including its line endings.
// Zero values select the defaults.
type Limits struct {
	StatusBytes     int
	LineBytes       int
	ResponseLines   int
	OverviewBytes   int
	HeaderBytes     int
	BodyBytes       int
	CompressedBytes int
	PipelineDepth   int
	PipelineBytes   int
}

func (l Limits) defaults() (Limits, error) {
	bounds := []struct {
		value    *int
		fallback int
	}{
		{&l.StatusBytes, 4096},
		{&l.LineBytes, 1 << 20},
		{&l.ResponseLines, 100_000},
		{&l.OverviewBytes, 64 << 20},
		{&l.HeaderBytes, 2 << 20},
		{&l.BodyBytes, 16 << 20},
		{&l.CompressedBytes, 64 << 20},
		{&l.PipelineDepth, DefaultPipelineDepth},
		{&l.PipelineBytes, DefaultPipelineBytes},
	}
	for _, bound := range bounds {
		if *bound.value < 0 {
			return Limits{}, errors.New("NNTP limits must be positive")
		}
		if *bound.value == 0 {
			*bound.value = bound.fallback
		}
	}
	return l, nil
}

type Config struct {
	Address        string
	TLS            bool
	TLSConfig      *tls.Config
	Username       string
	Password       string
	ConnectTimeout time.Duration
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	Limits         Limits
	Pipeline       bool
	Compression    bool
}

// StatusError omits provider reply text, which may contain secrets.
type StatusError struct {
	Operation string
	Code      int
	reason    error
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("NNTP %s returned status %d", e.Operation, e.Code)
}

func (e *StatusError) Unwrap() error { return e.reason }

type consumerError struct{ error }

// Conn belongs to one worker. Only Close and Usable can be called concurrently
// with an operation.
type Conn struct {
	raw         net.Conn
	socket      net.Conn
	reader      *bufio.Reader
	cfg         Config
	compression bool
	closed      atomic.Bool
}

func Dial(ctx context.Context, cfg Config) (*Conn, error) {
	limits, err := cfg.Limits.defaults()
	if err != nil {
		return nil, err
	}
	cfg.Limits = limits
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 15 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = time.Minute
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 15 * time.Second
	}
	if cfg.Username != "" {
		if !validCommand("AUTHINFO USER "+cfg.Username) ||
			!validCommand("AUTHINFO PASS "+cfg.Password) {
			return nil, errors.New("invalid NNTP credentials format")
		}
	}

	connectCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	var dialer net.Dialer
	raw, err := dialer.DialContext(connectCtx, "tcp", cfg.Address)
	if err != nil {
		return nil, operationError(connectCtx, "connect", err)
	}

	var socket net.Conn = raw
	if cfg.TLS {
		tlsConfig := &tls.Config{}
		if cfg.TLSConfig != nil {
			tlsConfig = cfg.TLSConfig.Clone()
		}
		if tlsConfig.MinVersion == 0 {
			tlsConfig.MinVersion = tls.VersionTLS12
		}
		if tlsConfig.ServerName == "" {
			tlsConfig.ServerName, _, _ = net.SplitHostPort(cfg.Address)
		}
		tlsSocket := tls.Client(raw, tlsConfig)
		if err := tlsSocket.HandshakeContext(connectCtx); err != nil {
			_ = raw.Close()
			return nil, operationError(connectCtx, "TLS handshake", err)
		}
		socket = tlsSocket
	}

	conn := &Conn{raw: raw, socket: socket, reader: bufio.NewReaderSize(socket, bufferSize), cfg: cfg}
	if err := conn.initialize(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c *Conn) initialize(ctx context.Context) error {
	finish, err := c.start(ctx)
	if err != nil {
		return err
	}
	defer finish()

	status, _, err := c.receive(ctx, "greeting")
	if err != nil {
		return err
	}
	if status.code != 200 && status.code != 201 {
		return status.failure("greeting", 0)
	}

	if c.cfg.Username != "" {
		operation := "AUTHINFO USER"
		status, _, err = c.command(ctx, operation+" "+c.cfg.Username, operation)
		if err == nil && status.code == 381 {
			operation = "AUTHINFO PASS"
			status, _, err = c.command(ctx, operation+" "+c.cfg.Password, operation)
		}
		if errors.Is(err, ErrTimeout) {
			return fmt.Errorf("%w (%s)", ErrLoginTimeout, operation)
		}
		if err != nil {
			return err
		}
		if status.code != 281 {
			return status.failure(operation, 0)
		}
	}
	if c.cfg.Compression {
		status, _, err = c.command(ctx, "XFEATURE COMPRESS GZIP", "XFEATURE")
		if err != nil {
			return err
		}
		switch status.code {
		case 290:
			c.compression = true
		case 500, 501, 502, 503:
			if failure := status.failure("XFEATURE", 0); errors.Is(failure, ErrQuota) {
				return failure
			}
		default:
			return status.failure("XFEATURE", 0)
		}
	}
	return nil
}

// Usable reports whether the connection is still aligned and open locally.
// The next operation detects remote closure.
func (c *Conn) Usable() bool { return !c.closed.Load() }

func (c *Conn) Compressed() bool { return c.compression }

// Quit ends an idle session. An interrupted or unaligned connection must use Close.
func (c *Conn) Quit(ctx context.Context) error {
	defer c.Close()
	finish, err := c.start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	status, _, err := c.command(ctx, "QUIT", "QUIT")
	if err == nil && status.code != 205 {
		return status.failure("QUIT", 0)
	}
	return err
}

func (c *Conn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	return c.raw.Close()
}

func (c *Conn) start(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !c.Usable() {
		return nil, ErrClosed
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.socket.SetDeadline(time.Now())
		close(interrupted)
	})
	return func() {
		if !stop() {
			<-interrupted
		}
		if c.Usable() {
			_ = c.socket.SetDeadline(time.Time{})
		}
	}, nil
}

func (c *Conn) unsafe(ctx context.Context, operation string, failure error) error {
	_ = c.Close()
	return operationError(ctx, operation, failure)
}

func operationError(ctx context.Context, operation string, failure error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("NNTP %s: %w", operation, err)
	}
	var callbackFailure consumerError
	if errors.As(failure, &callbackFailure) {
		return callbackFailure.error
	}
	var networkError net.Error
	if errors.As(failure, &networkError) && networkError.Timeout() {
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return fmt.Errorf("NNTP %s: %w", operation, context.DeadlineExceeded)
		}
		return fmt.Errorf("NNTP %s: %w", operation, ErrTimeout)
	}
	if errors.Is(failure, io.EOF) || errors.Is(failure, io.ErrUnexpectedEOF) || errors.Is(failure, net.ErrClosed) {
		return fmt.Errorf("NNTP %s: %w: %w", operation, ErrClosed, failure)
	}
	return fmt.Errorf("NNTP %s: %w", operation, failure)
}

func networkDeadline(ctx context.Context, deadline time.Time, set func(time.Time) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	if err := set(deadline); err != nil {
		return err
	}
	// Cancellation may have set an immediate deadline just before set ran.
	return ctx.Err()
}

func validCommand(command string) bool {
	return command != "" && len(command)+2 <= maxCommandBytes && !strings.ContainsAny(command, "\r\n\x00")
}

func (c *Conn) send(ctx context.Context, operation, commands string) error {
	if err := networkDeadline(ctx, time.Now().Add(c.cfg.WriteTimeout), c.socket.SetWriteDeadline); err != nil {
		return c.unsafe(ctx, operation, err)
	}
	written, err := io.WriteString(c.socket, commands)
	if err == nil && written != len(commands) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return c.unsafe(ctx, operation, err)
	}
	return nil
}

func (c *Conn) receive(ctx context.Context, operation string) (response, time.Time, error) {
	deadline := time.Now().Add(c.cfg.ReadTimeout)
	if err := networkDeadline(ctx, deadline, c.socket.SetReadDeadline); err != nil {
		return response{}, deadline, c.unsafe(ctx, operation, err)
	}
	status, err := readStatus(c.reader, c.cfg.Limits.StatusBytes)
	if err != nil {
		return response{}, deadline, c.unsafe(ctx, operation, err)
	}
	return status, deadline, nil
}

func (c *Conn) command(ctx context.Context, command, operation string) (response, time.Time, error) {
	if err := c.send(ctx, operation, command+"\r\n"); err != nil {
		return response{}, time.Time{}, err
	}
	return c.receive(ctx, operation)
}
