package inbound

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/dandan002/mailsend/internal/netaddr"
)

// limits are how much of the server's attention strangers can have.
type limits struct {
	// all and each are the most connections at once: altogether, and from one address.
	all, each int
	// idle is how long to wait for a client to say something, and life how long a connection can last whatever it says.
	idle, life time.Duration
}

var usual = limits{all: 200, each: 10, idle: time.Minute, life: 30 * time.Minute}

// Limit keeps one sender from using up the connections everyone's mail comes in by. Those over the limit are told to
// come back later, which mail servers do.
func Limit(l net.Listener) net.Listener { return usual.on(l) }

func (m limits) on(l net.Listener) net.Listener {
	return &listener{Listener: l, limits: m, open: map[netip.Prefix]int{}}
}

type listener struct {
	net.Listener
	limits
	mu    sync.Mutex
	total int
	open  map[netip.Prefix]int
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from, known := source(c)
		if !l.enter(from, known) {
			go turnAway(c)
			continue
		}
		return &conn{Conn: c, idle: l.idle, end: time.Now().Add(l.life), leave: sync.OnceFunc(func() { l.left(from, known) })}, nil
	}
}

// source is who a connection is from. Behind some proxies and Docker setups everyone seems to be one private address,
// which then can't have a limit of its own.
func source(c net.Conn) (netip.Prefix, bool) {
	ap, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil || !netaddr.Public(ap.Addr()) {
		return netip.Prefix{}, false
	}
	return netaddr.Network(ap.Addr()), true
}

func (l *listener) enter(from netip.Prefix, known bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.all || known && l.open[from] >= l.each {
		return false
	}
	l.total++
	if known {
		l.open[from]++
	}
	return true
}

func (l *listener) left(from netip.Prefix, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if !known {
		return
	}
	if l.open[from]--; l.open[from] == 0 {
		delete(l.open, from)
	}
}

func turnAway(c net.Conn) {
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("421 4.7.0 Too many connections, please try again later\r\n"))
	c.Close()
}

// conn gives up on a client that says nothing for too long, or never finishes.
type conn struct {
	net.Conn
	idle  time.Duration
	end   time.Time
	leave func()
}

func (c *conn) Read(b []byte) (int, error) {
	by := time.Now().Add(c.idle)
	if by.After(c.end) {
		by = c.end
	}
	if err := c.SetReadDeadline(by); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

func (c *conn) Close() error {
	defer c.leave()
	return c.Conn.Close()
}
