// Package nntptest serves local, scripted NNTP transcripts.
package nntptest

import (
	"bufio"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type Step struct {
	Command      string
	Respond      func(command string) string
	Received     chan<- struct{}
	NoCommandFor time.Duration
	Wait         <-chan struct{}
	Reply        []string
}

// Listen runs one script for each accepted client. A script can withhold
// a reply using Wait and disconnects when its final step completes.
func Listen(t testing.TB, tlsConfig *tls.Config, scripts ...[]Step) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var workers sync.WaitGroup
	workers.Go(func() {
		for _, script := range scripts {
			raw, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					t.Errorf("accept scripted NNTP connection: %v", err)
				}
				return
			}
			workers.Go(func() {
				defer raw.Close()
				done := make(chan struct{})
				defer close(done)
				workers.Go(func() {
					select {
					case <-stop:
						_ = raw.Close()
					case <-done:
					}
				})
				var conn net.Conn = raw
				if tlsConfig != nil {
					conn = tls.Server(raw, tlsConfig)
				}
				serve(t, conn, stop, script)
			})
		}
	})
	t.Cleanup(func() {
		close(stop)
		_ = listener.Close()
		workers.Wait()
	})
	return listener.Addr().String()
}

func serve(t testing.TB, conn net.Conn, stop <-chan struct{}, script []Step) {
	reader := bufio.NewReader(conn)
	for _, step := range script {
		if step.Respond != nil {
			command, err := reader.ReadString('\n')
			if err != nil {
				t.Errorf("reading NNTP command: %v", err)
				return
			}
			step.Reply = []string{step.Respond(strings.TrimSuffix(command, "\r\n"))}
		}
		if step.Command != "" {
			command, err := reader.ReadString('\n')
			if err != nil {
				t.Errorf("reading expected NNTP command %q: %v", step.Command, err)
				return
			}
			if command != step.Command+"\r\n" {
				t.Errorf("NNTP command %q, want %q", strings.TrimSuffix(command, "\r\n"), step.Command)
				return
			}
		}
		if step.Received != nil {
			select {
			case step.Received <- struct{}{}:
			case <-stop:
				return
			}
		}
		if step.NoCommandFor > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(step.NoCommandFor))
			command, err := reader.ReadString('\n')
			_ = conn.SetReadDeadline(time.Time{})
			var netErr net.Error
			if !errors.As(err, &netErr) || !netErr.Timeout() || command != "" {
				t.Errorf("unexpected queued NNTP command %q: %v", command, err)
				return
			}
		}
		if step.Wait != nil {
			select {
			case <-step.Wait:
			case <-stop:
				return
			}
		}
		for _, chunk := range step.Reply {
			if _, err := io.WriteString(conn, chunk); err != nil {
				// A scripted rejection or malformed reply can close the client
				// before all the invalid bytes are written.
				return
			}
		}
	}
}
