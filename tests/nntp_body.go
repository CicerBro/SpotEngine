package tests

import (
	"bufio"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
)

type BodyServer struct {
	Address  string
	listener net.Listener
	bodies   map[string]string

	mu        sync.Mutex
	sockets   map[net.Conn]struct{}
	requests  []string
	closing   bool
	workers   sync.WaitGroup
	closeOnce sync.Once
}

func ServeBodies(t testing.TB, bodies map[string]string) *BodyServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &BodyServer{
		Address: listener.Addr().String(), listener: listener,
		bodies: maps.Clone(bodies), sockets: make(map[net.Conn]struct{}),
	}
	server.workers.Go(server.serve)
	t.Cleanup(server.Close)
	return server
}

func (s *BodyServer) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *BodyServer) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		_ = s.listener.Close()
		for socket := range s.sockets {
			_ = socket.Close()
		}
		s.mu.Unlock()
		s.workers.Wait()
	})
}

func (s *BodyServer) serve() {
	for {
		socket, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			_ = socket.Close()
			return
		}
		s.sockets[socket] = struct{}{}
		s.workers.Go(func() { s.serveSocket(socket) })
		s.mu.Unlock()
	}
}

func (s *BodyServer) serveSocket(socket net.Conn) {
	defer func() {
		_ = socket.Close()
		s.mu.Lock()
		delete(s.sockets, socket)
		s.mu.Unlock()
	}()

	if _, err := fmt.Fprint(socket, "200 fixture server\r\n"); err != nil {
		return
	}
	input := bufio.NewReader(socket)
	for {
		line, err := input.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.TrimSpace(line)
		if command == "QUIT" {
			_, _ = fmt.Fprint(socket, "205 closing\r\n")
			return
		}
		id, found := strings.CutPrefix(command, "BODY <")
		id, terminated := strings.CutSuffix(id, ">")
		if !found || !terminated {
			if _, err := fmt.Fprint(socket, "500 unexpected command\r\n"); err != nil {
				return
			}
			continue
		}
		s.mu.Lock()
		s.requests = append(s.requests, id)
		body, present := s.bodies[id]
		s.mu.Unlock()
		if !present {
			if _, err := fmt.Fprint(socket, "430 no article\r\n"); err != nil {
				return
			}
			continue
		}
		out := bufio.NewWriter(socket)
		fmt.Fprintf(out, "222 0 <%s> body follows\r\n", id)
		for line := range strings.SplitSeq(body, "\r\n") {
			if strings.HasPrefix(line, ".") {
				_ = out.WriteByte('.')
			}
			fmt.Fprint(out, line, "\r\n")
		}
		fmt.Fprint(out, ".\r\n")
		if err := out.Flush(); err != nil {
			return
		}
	}
}
