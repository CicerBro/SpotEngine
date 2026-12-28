package nntp_test

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"app/nntp"
	"app/nntp/nntptest"
)

var greeting = reply("", "201 no posting\r\n")

func reply(command string, chunks ...string) nntptest.Step {
	return nntptest.Step{Command: command, Reply: chunks}
}

func connect(t *testing.T, cfg nntp.Config, steps ...nntptest.Step) *nntp.Conn {
	t.Helper()
	cfg.Address = nntptest.Listen(t, nil, append([]nntptest.Step{greeting}, steps...))
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = time.Second
	}
	conn, err := nntp.Dial(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func head(t *testing.T, conn *nntp.Conn, request nntp.HeadRequest) ([][]byte, error) {
	t.Helper()
	results, err := conn.HeadBatch(t.Context(), []nntp.HeadRequest{request})
	return results[0].Lines, cmp.Or(err, results[0].Err)
}

func TestGroupOverviewAndBinaryBody(t *testing.T) {
	conn := connect(t, nntp.Config{},
		reply("GROUP alt.test", "211 71 42 150 alt.test\r\n"),
		reply("XOVER 42-43", "224 overview\r", "\n42\tsubject\tauthor\tdate\t<spot@test>\r\n.\r\n"),
		reply("XOVER 44-46", "420 no articles in range\r\n"),
		reply("BODY <spot@test>", "222 0 <spot@test> body\r\n", "..\x00\xff\r\n\r\n.\r\n"),
		reply("DATE", "111 20261228120000\r\n"),
	)
	ctx := t.Context()
	group, err := conn.Group(ctx, "alt.test")
	if err != nil || group != (nntp.Group{Count: 71, First: 42, Last: 150, Name: "alt.test"}) {
		t.Fatalf("group=%+v err=%v", group, err)
	}
	overview, err := conn.XOver(ctx, 42, 43, 1)
	if err != nil || len(overview) != 1 || string(overview[0]) != "42\tsubject\tauthor\tdate\t<spot@test>" {
		t.Fatalf("overview=%q err=%v", overview, err)
	}
	if empty, err := conn.XOver(ctx, 44, 46, 1); err != nil || len(empty) != 0 {
		t.Fatalf("empty overview=%q err=%v", empty, err)
	}
	var lines [][]byte
	err = conn.BodyEach(ctx, "<spot@test>", func(line []byte) error {
		lines = append(lines, bytes.Clone(line))
		return nil
	})
	if err != nil || len(lines) != 2 || !bytes.Equal(lines[0], []byte{'.', 0x00, 0xff}) || len(lines[1]) != 0 {
		t.Fatalf("body=%q err=%v", lines, err)
	}
	if err := conn.Ping(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMissingStatusMustMatchTheRequestType(t *testing.T) {
	conn := connect(t, nntp.Config{},
		reply("HEAD <missing@test>", "430 article missing\r\n"),
		reply("HEAD 42", "423 article number missing\r\n"),
		reply("HEAD 43", "430 unexpected message ID status\r\n"),
	)
	if _, err := head(t, conn, nntp.HeadRequest{MessageID: "missing@test"}); !errors.Is(err, nntp.ErrMissing) || !conn.Usable() {
		t.Fatalf("missing ID err=%v usable=%v", err, conn.Usable())
	}
	if _, err := head(t, conn, nntp.HeadRequest{Number: 42}); !errors.Is(err, nntp.ErrMissing) || !conn.Usable() {
		t.Fatalf("missing number err=%v usable=%v", err, conn.Usable())
	}
	_, err := head(t, conn, nntp.HeadRequest{Number: 43})
	if !errors.Is(err, nntp.ErrProtocol) || errors.Is(err, nntp.ErrMissing) || conn.Usable() {
		t.Fatalf("wrong status err=%v usable=%v", err, conn.Usable())
	}
}

func TestProviderQuotaAndAuthentication(t *testing.T) {
	t.Run("quota", func(t *testing.T) {
		address := nntptest.Listen(t, nil, []nntptest.Step{reply("", "400 Too many connections for this account\r\n")})
		_, err := nntp.Dial(t.Context(), nntp.Config{Address: address})
		if !errors.Is(err, nntp.ErrQuota) {
			t.Fatalf("expected quota refusal, got %v", err)
		}
	})
	t.Run("reject redacts echoed credentials", func(t *testing.T) {
		address := nntptest.Listen(t, nil, []nntptest.Step{
			greeting,
			reply("AUTHINFO USER fixture", "381 password required\r\n"),
			reply("AUTHINFO PASS fixture-secret", "481 fixture-secret denied\r\n"),
		})
		_, err := nntp.Dial(t.Context(), nntp.Config{
			Address: address, Username: "fixture", Password: "fixture-secret",
		})
		var status *nntp.StatusError
		if !errors.As(err, &status) || status.Code != 481 || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatalf("unexpected authentication result: %v", err)
		}
	})
}

func TestTLSVerifiesTrustAndHostname(t *testing.T) {
	serverConfig, roots := testCertificate(t)
	tests := []struct {
		name        string
		tlsConfig   *tls.Config
		wantSuccess bool
	}{
		{name: "untrusted"},
		{name: "wrong hostname", tlsConfig: &tls.Config{RootCAs: roots, ServerName: "wrong.example"}},
		{name: "trusted host", tlsConfig: &tls.Config{RootCAs: roots}, wantSuccess: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			address := nntptest.Listen(t, serverConfig, []nntptest.Step{greeting})
			conn, err := nntp.Dial(t.Context(), nntp.Config{Address: address, TLS: true, TLSConfig: tt.tlsConfig})
			if conn != nil {
				defer conn.Close()
			}
			if (err == nil) != tt.wantSuccess {
				t.Fatalf("TLS success=%v err=%v", err == nil, err)
			}
		})
	}
}

func testCertificate(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "NNTP fixture"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}, roots
}

func TestFramingFailureDiscardsPartialOverview(t *testing.T) {
	tests := []struct {
		name   string
		limits nntp.Limits
		data   []string
		stall  bool
		want   error
	}{
		{
			name: "oversized unterminated line", limits: nntp.Limits{LineBytes: 16},
			data: []string{"224 overview\r\n", strings.Repeat("x", 16)}, stall: true, want: nntp.ErrLimit,
		},
		{
			name: "cumulative bytes across lines", limits: nntp.Limits{OverviewBytes: 10},
			data: []string{"224 overview\r\none\r\n", "two\r\n", "three\r\n.\r\n"}, want: nntp.ErrLimit,
		},
		{
			name: "cumulative line count", limits: nntp.Limits{ResponseLines: 2},
			data: []string{"224 overview\r\na\r\n", "b\r\n", "c\r\n.\r\n"}, want: nntp.ErrLimit,
		},
		{
			name: "truncation", data: []string{"224 overview\r\none\r\npar"}, want: nntp.ErrClosed,
		},
		{
			name: "malformed status", data: []string{"224overview\r\n"}, want: nntp.ErrProtocol,
		},
		{
			name: "changed status continuation code", data: []string{"224-continued\r\n400 final\r\n"}, want: nntp.ErrProtocol,
		},
		{
			name: "bare linefeed", data: []string{"224 overview\r\nnot CRLF\n.\r\n"}, want: nntp.ErrProtocol,
		},
		{
			name: "unescaped dot", data: []string{"224 overview\r\n.unescaped\r\n.\r\n"}, want: nntp.ErrProtocol,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := []nntptest.Step{reply("XOVER 1-3", tt.data...)}
			if tt.stall {
				script = append(script, nntptest.Step{Wait: make(chan struct{})})
			}
			conn := connect(t, nntp.Config{Limits: tt.limits}, script...)
			lines, err := conn.XOver(t.Context(), 1, 3, 1)
			if lines != nil || !errors.Is(err, tt.want) || conn.Usable() {
				t.Fatalf("overview=%q error=%v usable=%v", lines, err, conn.Usable())
			}
		})
	}
}

func TestPipelineMatchesReorderedRepliesAndPreservesFollowingFrames(t *testing.T) {
	third := frame(t, "gzip", "Subject: third\r\n")
	first := frame(t, "zlib", "Subject: first.\r\n")
	conn := connect(t, nntp.Config{Pipeline: true, Compression: true},
		reply("XFEATURE COMPRESS GZIP", "290 compression enabled\r\n"),
		reply("HEAD 1"),
		reply("HEAD <missing@test>"),
		reply("HEAD <third@test>",
			"221 0 <third@test> COMPRESS=GZIP\r\n"+third+".\r\n430 missing\r\n",
			"221 1 <first@test> COMPRESS=GZIP\r\n"+first[:3],
			first[3:]+".\r\n",
		),
		reply("HEAD <next@test>", "221 0 <next@test> headers\r\nSubject: next\r\n.\r\n"),
	)
	results, err := conn.HeadBatch(t.Context(), []nntp.HeadRequest{
		{Number: 1, MessageID: "first@test"},
		{MessageID: "missing@test"},
		{MessageID: "third@test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 || len(results[0].Lines) != 1 || string(results[0].Lines[0]) != "Subject: first." ||
		!errors.Is(results[1].Err, nntp.ErrMissing) || len(results[2].Lines) != 1 || string(results[2].Lines[0]) != "Subject: third" {
		t.Fatalf("unexpected HEAD results %+v", results)
	}
	if next, err := head(t, conn, nntp.HeadRequest{MessageID: "next@test"}); err != nil || len(next) != 1 || string(next[0]) != "Subject: next" {
		t.Fatalf("following reply=%q error=%v", next, err)
	}
}

func frame(t *testing.T, codec, payload string) string {
	t.Helper()
	var buffer bytes.Buffer
	var writer io.WriteCloser
	var err error
	if codec == "gzip" {
		writer, err = gzip.NewWriterLevel(&buffer, gzip.NoCompression)
	} else {
		writer, err = zlib.NewWriterLevel(&buffer, zlib.NoCompression)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func TestPipelineBoundsOutstandingCommands(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config nntp.Config
		window int
	}{
		{name: "sequential default", window: 1},
		{name: "depth", config: nntp.Config{Pipeline: true, Limits: nntp.Limits{PipelineDepth: 2}}, window: 2},
		{name: "bytes", config: nntp.Config{Pipeline: true, Limits: nntp.Limits{PipelineBytes: 16}}, window: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var script []nntptest.Step
			var requests []nntp.HeadRequest
			for i := 1; i <= 4; i++ {
				requests = append(requests, nntp.HeadRequest{Number: int64(i)})
			}
			for first := 1; first <= len(requests); first += tt.window {
				var response strings.Builder
				for i := first; i < first+tt.window; i++ {
					number := strconv.Itoa(i)
					script = append(script, reply("HEAD "+number))
					response.WriteString("221 " + number + " <item" + number + "@test>\r\n.\r\n")
				}
				script = append(script, nntptest.Step{NoCommandFor: 20 * time.Millisecond, Reply: []string{response.String()}})
			}
			conn := connect(t, tt.config, script...)
			results, err := conn.HeadBatch(t.Context(), requests)
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range results {
				if result.Err != nil {
					t.Fatalf("unresolved request: %+v", result)
				}
			}
		})
	}
}

func TestPipelineRetainsCompletedItemsAndIdentifiesTimedOutBody(t *testing.T) {
	conn := connect(t, nntp.Config{Pipeline: true, ReadTimeout: 100 * time.Millisecond},
		reply("HEAD 1"),
		reply("HEAD 2"),
		reply("HEAD 3", "221 3 <third@test>\r\nSubject: third\r\n.\r\n221 2 <second@test>\r\n"),
		nntptest.Step{Wait: make(chan struct{})},
	)
	results, err := conn.HeadBatch(t.Context(), []nntp.HeadRequest{{Number: 1}, {Number: 2}, {Number: 3}})
	if !errors.Is(err, nntp.ErrTimeout) || conn.Usable() {
		t.Fatalf("pipeline err=%v usable=%v", err, conn.Usable())
	}
	if !errors.Is(results[0].Err, nntp.ErrUnresolved) || errors.Is(results[0].Err, nntp.ErrTimeout) ||
		!errors.Is(results[1].Err, nntp.ErrUnresolved) || !errors.Is(results[1].Err, nntp.ErrTimeout) ||
		results[2].Err != nil || len(results[2].Lines) != 1 || string(results[2].Lines[0]) != "Subject: third" {
		t.Fatalf("unexpected outcomes %+v", results)
	}
}

func TestPipelineDiscardsAmbiguousReply(t *testing.T) {
	conn := connect(t, nntp.Config{Pipeline: true},
		reply("HEAD 1"),
		reply("HEAD 2", "221 headers\r\nSubject: ambiguous\r\n.\r\n"),
	)
	results, err := conn.HeadBatch(t.Context(), []nntp.HeadRequest{{Number: 1}, {Number: 2}})
	if !errors.Is(err, nntp.ErrProtocol) || conn.Usable() {
		t.Fatalf("pipeline err=%v usable=%v", err, conn.Usable())
	}
	for _, result := range results {
		if !errors.Is(result.Err, nntp.ErrUnresolved) || result.Lines != nil {
			t.Fatalf("unexpected result %+v", result)
		}
	}
}

func TestCompressedInputAndExpansionBudgets(t *testing.T) {
	for _, codec := range []string{"zlib", "gzip"} {
		t.Run(codec, func(t *testing.T) {
			content := "Subject: first\r\nSubject: second\r\n"
			wire := frame(t, codec, content)
			for _, tt := range []struct {
				name   string
				limits nntp.Limits
				wire   string
				want   error
			}{
				{
					name:   "exact bounds",
					limits: nntp.Limits{HeaderBytes: len(content), CompressedBytes: len(wire), ResponseLines: 2},
					wire:   wire,
				},
				{
					name:   "compressed bytes",
					limits: nntp.Limits{HeaderBytes: len(content), CompressedBytes: len(wire) - 1},
					wire:   wire, want: nntp.ErrLimit,
				},
				{
					name:   "expanded bytes",
					limits: nntp.Limits{HeaderBytes: len(content) - 1, CompressedBytes: len(wire)},
					wire:   wire, want: nntp.ErrLimit,
				},
				{
					name:   "expanded lines",
					limits: nntp.Limits{HeaderBytes: len(content), ResponseLines: 1},
					wire:   wire, want: nntp.ErrLimit,
				},
				{
					name: "invalid checksum",
					wire: wire[:len(wire)-1] + string([]byte{wire[len(wire)-1] ^ 1}),
					want: nntp.ErrProtocol,
				},
			} {
				t.Run(tt.name, func(t *testing.T) {
					conn := connect(t, nntp.Config{Compression: true, Limits: tt.limits},
						reply("XFEATURE COMPRESS GZIP", "290 compression enabled\r\n"),
						reply("HEAD <test@fixture>", "221 0 <test@fixture> COMPRESS=GZIP\r\n"+tt.wire+".\r\n"),
					)
					lines, err := head(t, conn, nntp.HeadRequest{MessageID: "test@fixture"})
					if tt.want == nil {
						if err != nil || len(lines) != 2 || !conn.Usable() {
							t.Fatalf("lines=%q err=%v usable=%v", lines, err, conn.Usable())
						}
					} else if !errors.Is(err, tt.want) || lines != nil || conn.Usable() {
						t.Fatalf("lines=%q err=%v usable=%v", lines, err, conn.Usable())
					}
				})
			}
		})
	}
}

func TestCompressedFrameCanEndTheLastLine(t *testing.T) {
	payload := "Subject: compressed"
	wire := frame(t, "gzip", payload)
	conn := connect(t, nntp.Config{Compression: true, Limits: nntp.Limits{LineBytes: len(payload)}},
		reply("XFEATURE COMPRESS GZIP", "290 compression enabled\r\n"),
		reply("HEAD <test@fixture>", "221 COMPRESS=GZIP\r\n"+wire+".\r\n"),
	)
	lines, err := head(t, conn, nntp.HeadRequest{MessageID: "test@fixture"})
	if err != nil || len(lines) != 1 || string(lines[0]) != payload {
		t.Fatalf("lines=%q err=%v", lines, err)
	}
}

func TestCompressedOverviewWithWrappedMarkerPreservesNextReply(t *testing.T) {
	for _, codec := range []string{"zlib", "gzip"} {
		wire := frame(t, codec, "1\tOverview\r\n")
		conn := connect(t, nntp.Config{Compression: true, Pipeline: true},
			reply("XFEATURE COMPRESS GZIP", "290 compression enabled\r\n"),
			reply("XOVER 1-1", "224 Overview [COMPRESS=GZIP]\r\n"+wire+"\r\n.\r\n"),
			reply("DATE", "111 20261228120000\r\n"),
		)
		lines, err := conn.XOver(t.Context(), 1, 1, 1)
		if err != nil || len(lines) != 1 || string(lines[0]) != "1\tOverview" {
			t.Fatalf("%s overview = %q, %v", codec, lines, err)
		}
		if err := conn.Ping(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParallelOverviewLimitsEachPartBeforeBuffering(t *testing.T) {
	conn := connect(t, nntp.Config{Limits: nntp.Limits{OverviewBytes: 16}},
		reply("XOVER 1-2", "224 Overview\r\n1234567\r\n.\r\n"))
	if rows, err := conn.XOver(t.Context(), 1, 2, 2); !errors.Is(err, nntp.ErrLimit) || rows != nil || conn.Usable() {
		t.Fatalf("oversized part = %q, %v", rows, err)
	}
	conn = connect(t, nntp.Config{}, reply("XOVER 1-1", "224 Overview\r\n1\r\n2\r\n.\r\n"))
	if rows, err := conn.XOver(t.Context(), 1, 1, 2); !errors.Is(err, nntp.ErrProtocol) || rows != nil || conn.Usable() {
		t.Fatalf("too many rows = %q, %v", rows, err)
	}
}

func TestHighlyCompressedOutputExceedsExpansionLimit(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(writer, strings.Repeat("X", 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	conn := connect(t, nntp.Config{Compression: true, Limits: nntp.Limits{HeaderBytes: 64}},
		reply("XFEATURE COMPRESS GZIP", "290 compression enabled\r\n"),
		reply("HEAD <test@fixture>", "221 0 <test@fixture> COMPRESS=GZIP\r\n"+compressed.String()+".\r\n"),
	)
	lines, err := head(t, conn, nntp.HeadRequest{MessageID: "test@fixture"})
	if !errors.Is(err, nntp.ErrLimit) || lines != nil || conn.Usable() {
		t.Fatalf("lines=%q err=%v usable=%v", lines, err, conn.Usable())
	}
}

func TestInvalidPipelineCommandDoesNotWrite(t *testing.T) {
	conn := connect(t, nntp.Config{Pipeline: true}, reply("DATE", "111 20261228120000\r\n"))
	_, err := conn.HeadBatch(t.Context(), []nntp.HeadRequest{{Number: 1}, {MessageID: "test@fixture\r\nQUIT"}})
	if err == nil || !conn.Usable() {
		t.Fatalf("invalid input err=%v usable=%v", err, conn.Usable())
	}
	if err := conn.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionCancellationAndConcurrentClose(t *testing.T) {
	for _, externalClose := range []bool{false, true} {
		t.Run(strconv.FormatBool(externalClose), func(t *testing.T) {
			conn := connect(t, nntp.Config{ReadTimeout: 5 * time.Second},
				reply("BODY <test@fixture>", "222 0 <test@fixture>\r\nstart\r\n"),
				nntptest.Step{Wait: make(chan struct{})},
			)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- conn.BodyEach(ctx, "test@fixture", func([]byte) error {
					close(started)
					return nil
				})
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("body stream did not begin")
			}

			expected := context.Canceled
			if externalClose {
				_ = conn.Close()
				expected = nntp.ErrClosed
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, expected) || conn.Usable() {
					t.Fatalf("body err=%v usable=%v", err, conn.Usable())
				}
			case <-time.After(time.Second):
				t.Fatal("body read was not interrupted")
			}
		})
	}
}

func TestBodyConsumerTimeIsOutsideNetworkBudget(t *testing.T) {
	resume := make(chan struct{})
	const timeout = 100 * time.Millisecond
	conn := connect(t, nntp.Config{ReadTimeout: timeout},
		reply("BODY <test@fixture>", "222 0 <test@fixture>\r\nfirst\r\n"),
		nntptest.Step{Wait: resume, Reply: []string{"second\r\n.\r\n"}},
	)
	var lines []string
	err := conn.BodyEach(t.Context(), "test@fixture", func(line []byte) error {
		if len(lines) == 0 {
			time.Sleep(2 * timeout)
			close(resume)
		}
		lines = append(lines, string(line))
		return nil
	})
	if err != nil || len(lines) != 2 || lines[1] != "second" {
		t.Fatalf("body=%q err=%v", lines, err)
	}
}

func TestBodyConsumerErrorPreservesItsCause(t *testing.T) {
	conn := connect(t, nntp.Config{}, reply("BODY <test@fixture>", "222 0 <test@fixture>\r\nfirst\r\n.\r\n"))
	err := conn.BodyEach(t.Context(), "test@fixture", func([]byte) error {
		return context.DeadlineExceeded
	})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nntp.ErrTimeout) || conn.Usable() {
		t.Fatalf("body err=%v usable=%v", err, conn.Usable())
	}
}
