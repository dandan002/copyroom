package inbound

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// from is a connection that says it comes from somewhere else.
type from struct {
	net.Conn
	addr net.Addr
}

func (f from) RemoteAddr() net.Addr { return f.addr }

// senders is a listener whose connections come from the addresses given, in turn.
type senders struct {
	net.Listener
	mu    sync.Mutex
	addrs []string
}

func (s *senders) Accept() (net.Conn, error) {
	c, err := s.Listener.Accept()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, _ := net.ResolveTCPAddr("tcp", net.JoinHostPort(s.addrs[0], "4000"))
	s.addrs = s.addrs[1:]
	return from{c, a}, nil
}

func TestLimit(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &senders{Listener: inner}
	l := limits{all: 7, each: 2, idle: 200 * time.Millisecond, life: 700 * time.Millisecond}.on(s)
	defer l.Close()
	in := make(chan net.Conn, 20)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			in <- c
		}
	}()
	// connect is the server's end of a connection from an address, or nil if it was turned away.
	connect := func(addr string) (client, server net.Conn) {
		t.Helper()
		s.mu.Lock()
		s.addrs = append(s.addrs, addr)
		s.mu.Unlock()
		c, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		said := make(chan string, 1)
		go func() { line, _ := bufio.NewReader(c).ReadString('\n'); said <- line }()
		select {
		case server := <-in:
			return c, server
		case line := <-said:
			if !strings.HasPrefix(line, "421 ") {
				t.Errorf("turned away with %q", line)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
		return c, nil
	}
	open := func(addr string, want bool) net.Conn {
		t.Helper()
		_, c := connect(addr)
		if (c != nil) != want {
			t.Errorf("%s got in: %v", addr, c != nil)
		}
		return c
	}

	first := open("203.0.113.1", true)
	open("203.0.113.1", true)
	open("203.0.113.1", false)
	open("2001:4860::1", true)
	open("2001:4860::2", true)
	open("2001:4860::3", false)
	// Another network isn't held to that.
	open("2001:4860:0:1::1", true)
	// Closing twice makes room for one, not two.
	first.Close()
	first.Close()
	open("203.0.113.1", true)
	open("203.0.113.1", false)
	// Everyone behind Docker Desktop has the same private address, so only the total holds.
	open("192.168.65.1", true)
	open("192.168.65.1", true)
	open("192.168.65.1", false)
	open("198.51.100.9", false)
}

func TestSlowClients(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := limits{all: 9, each: 9, idle: 300 * time.Millisecond, life: time.Second}.on(inner)
	defer l.Close()
	// lasts is how long a client that says something this often is put up with.
	lasts := func(every time.Duration) time.Duration {
		client, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		server, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		began := time.Now()
		go func() {
			for range 100 {
				time.Sleep(every)
				if _, err := client.Write([]byte("x")); err != nil {
					return
				}
			}
		}()
		for {
			if _, err := server.Read(make([]byte, 1)); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("ended with %v", err)
				}
				return time.Since(began)
			}
		}
	}
	if d := lasts(time.Minute); d > 900*time.Millisecond {
		t.Errorf("a silent client had %s", d)
	}
	if d := lasts(50 * time.Millisecond); d < 900*time.Millisecond || d > 3*time.Second {
		t.Errorf("a slow client had %s", d)
	}
}
