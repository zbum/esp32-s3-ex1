// Package pushgateway sends one-shot metric samples to a Prometheus
// Pushgateway over HTTP/1.1. The gateway expects the text exposition
// format — one "<metric> <value>" per line, terminated by '\n'.
//
// Endpoint convention:
//
//	POST  http://<host>:<port>/metrics/job/<job>/instance/<instance>
//	body  metric_name 1234\n
//
// The implementation uses a fresh connection per push and a hand-written
// HTTP/1.1 request instead of net/http on purpose. TinyGo on ESP32-S3 runs
// over the lneto stack, which has a single TCP slot here: a pooled or
// lingering connection would starve the next push.
package pushgateway

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// ErrStatus is wrapped by the error Push returns when the server answered with
// a non-2xx status. The network works; the request or the server is at fault.
var ErrStatus = errors.New("pushgateway")

const defaultTimeout = 10 * time.Second

// DialFunc opens a TCP connection to a "host:port" address and must return
// within a small multiple of timeout. net.DialTimeout does not qualify on
// TinyGo, which ignores the timeout.
type DialFunc func(address string, timeout time.Duration) (net.Conn, error)

// Pusher targets a single Pushgateway URL of the form
// "http://<host>:<port>/metrics/job/<job>/instance/<instance>".
type Pusher struct {
	URL string
	// Timeout bounds both connection setup and all request/response I/O.
	// Non-positive values use the 10-second default.
	Timeout time.Duration
	// Trace receives diagnostic stage names immediately before and after
	// potentially blocking network operations. It may be nil.
	Trace func(string)

	dial DialFunc
	addr string
	path string
	host string
}

// Async runs at most one Push in a background goroutine, so a slow or failing
// push does not block sensor sampling.
type Async struct {
	push   func(string) error
	result chan error
}

// NewAsync wraps push with single-flight asynchronous execution.
func NewAsync(push func(string) error) *Async { return &Async{push: push} }

// Start begins a push unless one is already in flight.
func (a *Async) Start(body string) bool {
	if a == nil || a.push == nil || a.result != nil {
		return false
	}
	result := make(chan error, 1)
	a.result = result
	go func() {
		result <- a.push(body)
	}()
	return true
}

// Busy reports whether a push is in flight or its result was not polled yet.
func (a *Async) Busy() bool { return a != nil && a.result != nil }

// Poll reports a completed push. done is false while idle or still running.
func (a *Async) Poll() (done bool, err error) {
	if a == nil || a.result == nil {
		return false, nil
	}
	select {
	case err := <-a.result:
		a.result = nil
		return true, err
	default:
		return false, nil
	}
}

func (p *Pusher) trace(stage string) {
	if p.Trace != nil {
		p.Trace(stage)
	}
}

// New constructs a Pusher and pre-parses the URL into host/path components
// so Push doesn't have to reparse on every call. dial opens the connection for
// each push. Returns an empty-URL Pusher
// if url cannot be split — Push will then return an error on each call.
func New(url string, dial DialFunc) *Pusher {
	p := &Pusher{URL: url, dial: dial, Timeout: defaultTimeout}
	if !strings.HasPrefix(url, "http://") {
		return p
	}
	rest := strings.TrimPrefix(url, "http://")
	slash := strings.Index(rest, "/")
	if slash < 0 {
		p.addr = rest
		p.path = "/"
	} else {
		p.addr = rest[:slash]
		p.path = rest[slash:]
	}
	if colon := strings.LastIndex(p.addr, ":"); colon >= 0 {
		p.host = p.addr[:colon]
	} else {
		p.host = p.addr
	}
	return p
}

// Push opens a fresh TCP connection, writes a single HTTP/1.1 POST, reads the
// response status, and closes the socket.
//
// The request deliberately does not ask for "Connection: close". When the
// server closes first, lneto discards received data that has not been read
// yet, so a push that succeeded could be reported as failed. Errors
// from any of those steps come back to the caller verbatim — including
// lneto.ErrExhausted, which surfaces as "resource exhausted" and means the
// host stack ran out of sockets and the push needs to be tried later.
func (p *Pusher) Push(body string) error {
	if p == nil || p.URL == "" || p.addr == "" {
		return fmt.Errorf("pushgateway: URL not set")
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}

	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	p.trace("dial:start")
	conn, err := p.dial(p.addr, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	p.trace("dial:done")
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	p.trace("write:start")

	w := bufio.NewWriter(conn)
	fmt.Fprintf(w, "POST %s HTTP/1.1\r\n", p.path)
	fmt.Fprintf(w, "Host: %s\r\n", p.host)
	fmt.Fprintf(w, "User-Agent: TinyGo\r\n")
	fmt.Fprintf(w, "Content-Type: text/plain\r\n")
	fmt.Fprintf(w, "Content-Length: %d\r\n", len(body))
	fmt.Fprintf(w, "\r\n")
	w.WriteString(body)
	if err := w.Flush(); err != nil {
		return err
	}
	p.trace("write:done")

	r := bufio.NewReader(conn)
	p.trace("status:start")
	status, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	p.trace("status:done")
	status = strings.TrimSpace(status)
	if !strings.HasPrefix(status, "HTTP/1.1 2") && !strings.HasPrefix(status, "HTTP/1.0 2") {
		return fmt.Errorf("%w: %s", ErrStatus, status)
	}
	p.trace("done")
	return nil
}
