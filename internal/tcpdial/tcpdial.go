// Package tcpdial opens outbound TCP connections on an lneto stack with a
// hard upper bound on every step.
//
// net.Dial is not usable for unattended firmware on espradio v0.1.0 /
// lneto v0.1.0, for two reasons that both end in a permanently silent board:
//
//   - The dial has no timeout (StackBerkeley.Connect passes
//     context.Background()) and lneto has no retransmission timer, so one lost
//     SYN or SYN-ACK blocks the caller forever.
//   - Close only queues a FIN. If that FIN or its ACK is lost the connection
//     never reaches CLOSED and keeps the stack's only TCP slot, so every later
//     dial fails with "resource exhausted".
//
// Dialer aborts the connection on both paths, which always frees the slot.
package tcpdial

import (
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/x/xnet"
)

const (
	pollInterval = 5 * time.Millisecond

	// synTimeout bounds one connection attempt. lneto does not retransmit
	// SYNs, so recovering from a lost one means starting a new attempt.
	synTimeout = 3 * time.Second

	// closeTimeout bounds the FIN handshake before the connection is aborted.
	closeTimeout = 2 * time.Second

	txBufSize = 2048
	rxBufSize = 1024
	txPackets = 4
)

var (
	// ErrTimeout is returned when no attempt completed within the timeout.
	ErrTimeout = errors.New("tcpdial: connect timeout")
	// ErrRefused is returned when the peer actively rejected the connection.
	ErrRefused = errors.New("tcpdial: connection refused")
)

func pollBackoff(uint) time.Duration { return pollInterval }

// Dialer opens one connection at a time, reusing its buffers so a
// long-running device does not allocate several KB for every connection.
// It must not be used concurrently, and a connection it returned must be
// closed before the next Dial.
type Dialer struct {
	stack *xnet.StackAsync
	conn  tcp.Conn
	txBuf [txBufSize]byte
	rxBuf [rxBufSize]byte
}

// New returns a Dialer that opens connections on stack.
func New(stack *xnet.StackAsync) *Dialer {
	return &Dialer{stack: stack}
}

// Dial connects to addr, retrying with a fresh connection when an attempt
// goes unanswered. It returns within roughly timeout.
func (d *Dialer) Dial(addr netip.AddrPort, timeout time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(timeout)
	for {
		attempt := time.Now().Add(synTimeout)
		if attempt.After(deadline) {
			attempt = deadline
		}
		err := d.dialOnce(addr, attempt)
		if err == nil {
			return &conn{Conn: &d.conn}, nil
		}
		if err != ErrTimeout || !time.Now().Before(deadline) {
			return nil, err
		}
	}
}

func (d *Dialer) dialOnce(addr netip.AddrPort, deadline time.Time) error {
	d.conn.Abort() // Configure needs a closed connection.
	err := d.conn.Configure(tcp.ConnConfig{
		TxBuf:             d.txBuf[:],
		RxBuf:             d.rxBuf[:],
		TxPacketQueueSize: txPackets,
		RWBackoff:         lneto.BackoffStrategy(pollBackoff),
	})
	if err != nil {
		return err
	}
	localPort := uint16(49152 + d.stack.Prand32()%16384)
	if err := d.stack.DialTCP(&d.conn, localPort, addr); err != nil {
		d.conn.Abort()
		return err
	}
	for {
		switch state := d.conn.State(); {
		case state == tcp.StateEstablished || state == tcp.StateCloseWait:
			return nil
		case state == tcp.StateSynSent, state == tcp.StateSynRcvd,
			state == tcp.StateClosed && d.conn.RemotePort() != 0: // SYN not sent yet
			if !time.Now().Before(deadline) {
				d.conn.Abort()
				// Forget the peer's MAC so the next attempt sends a new
				// ARP request. Fails when addr is off-subnet: nothing to
				// forget then.
				_ = d.stack.DiscardResolveHardwareAddress6(addr.Addr())
				return ErrTimeout
			}
		default:
			d.conn.Abort()
			return ErrRefused
		}
		time.Sleep(pollInterval)
	}
}

// conn adapts tcp.Conn to net.Conn and gives Close a bounded lifetime.
type conn struct {
	*tcp.Conn
}

// Close performs the FIN handshake and aborts the connection if it does not
// finish in time. The TCP slot is free once Close returns.
func (c *conn) Close() error {
	err := c.Conn.Close()
	deadline := time.Now().Add(closeTimeout)
	for !c.Conn.State().IsClosed() && time.Now().Before(deadline) {
		time.Sleep(pollInterval)
	}
	c.Conn.Abort()
	if err == net.ErrClosed {
		return nil // The peer finished the close first.
	}
	return err
}

func (c *conn) LocalAddr() net.Addr {
	return &net.TCPAddr{Port: int(c.Conn.LocalPort())}
}

func (c *conn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: c.Conn.RemoteAddr(), Port: int(c.Conn.RemotePort())}
}
