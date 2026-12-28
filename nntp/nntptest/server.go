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

// Serve answers every command from any number of clients. An empty reply
// disconnects the client, which covers QUIT and providers that drop a connection.
func Serve(t testing.TB, respond func(command string) string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var clients sync.WaitGroup
	var mu sync.Mutex
	open := make(map[net.Conn]struct{})
	clients.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			open[conn] = struct{}{}
			mu.Unlock()
			clients.Go(func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				reply := "200 Ready\r\n"
				for reply != "" {
					if _, err := io.WriteString(conn, reply); err != nil {
						return
					}
					command, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					reply = respond(strings.TrimSuffix(command, "\r\n"))
				}
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		for conn := range open {
			_ = conn.Close()
		}
		mu.Unlock()
		clients.Wait()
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
