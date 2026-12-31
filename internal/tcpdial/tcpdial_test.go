package tcpdial

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/x/xnet"
)

const (
	flagFIN = 0x01
	flagSYN = 0x02
	flagACK = 0x10
)

var serverAddr = netip.MustParseAddrPort("10.0.0.2:9091")

// tcpFlags returns the TCP flags of an Ethernet frame, or 0 if it is not TCP.
func tcpFlags(frame []byte) byte {
	if len(frame) < 14+20+20 || binary.BigEndian.Uint16(frame[12:]) != 0x0800 || frame[14+9] != 6 {
		return 0
	}
	ihl := int(frame[14]&0xf) * 4
	return frame[14+ihl+13]
}

// wire joins two stacks. drop is asked about every frame that crosses it.
type wire struct {
	client, server *xnet.StackAsync
	drop           atomic.Value // func(fromClient bool, frame []byte) bool
}

func (w *wire) setDrop(f func(fromClient bool, frame []byte) bool) { w.drop.Store(f) }

func newStack(t *testing.T, last byte) *xnet.StackAsync {
	t.Helper()
	s := new(xnet.StackAsync)
	err := s.Reset(xnet.StackConfig{
		Hostname:          "test",
		RandSeed:          int64(last) + 1,
		StaticAddress:     netip.AddrFrom4([4]byte{10, 0, 0, last}),
		MaxActiveTCPPorts: 1, // same as the firmware
		HardwareAddress:   [6]byte{0xbe, 0xef, 0, 0, 0, last},
		MTU:               1500,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SetSubnet(netip.MustParsePrefix("10.0.0.0/24")) // on-subnet: exercises ARP
	return s
}

func newWire(t *testing.T) *wire {
	t.Helper()
	w := &wire{client: newStack(t, 1), server: newStack(t, 2)}
	w.setDrop(func(bool, []byte) bool { return false })
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 2048)
		move := func(from, to *xnet.StackAsync, fromClient bool) bool {
			n, _ := from.EgressEthernet(buf)
			if n > 0 && !w.drop.Load().(func(bool, []byte) bool)(fromClient, buf[:n]) {
				_ = to.IngressEthernet(buf[:n])
			}
			return n > 0
		}
		for {
			select {
			case <-stop:
				return
			default:
			}
			a := move(w.client, w.server, true)
			b := move(w.server, w.client, false)
			if !a && !b {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() { close(stop); wg.Wait() })
	return w
}

func stackGo(s *xnet.StackAsync) xnet.StackGo {
	return s.StackGo(lneto.BackoffStrategy(pollBackoff), xnet.StackGoConfig{
		ListenerPoolConfig: xnet.TCPPoolConfig{
			PoolSize: 4, QueueSize: 4, TxBufSize: 2048, RxBufSize: 2048,
			EstablishedTimeout: time.Second, ClosingTimeout: time.Second,
		},
	})
}

// serve answers every connection with one reply and then waits for the client
// to close, like an HTTP/1.1 server with keep-alive.
func (w *wire) serve(t *testing.T) {
	t.Helper()
	c, err := stackGo(w.server).Socket(context.Background(), "tcp", syscall.AF_INET, 1,
		net.TCPAddrFromAddrPort(serverAddr), nil)
	if err != nil {
		t.Fatal(err)
	}
	ln := c.(net.Listener)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 64)
			_ = c.SetDeadline(time.Now().Add(time.Second))
			if _, err := c.Read(buf); err == nil {
				_, _ = c.Write([]byte("ok"))
				_, _ = c.Read(buf) // returns once the client closes
			}
			_ = c.Close()
		}
	}()
}

func exchange(d *Dialer, timeout time.Duration) error {
	c, err := d.Dial(serverAddr, timeout)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if _, err := c.Write([]byte("hi")); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 2))
	return err
}

func dropFirstSYN() func(bool, []byte) bool {
	var dropped atomic.Bool
	return func(_ bool, f []byte) bool {
		return tcpFlags(f)&(flagSYN|flagACK) == flagSYN && !dropped.Swap(true)
	}
}

// TestStockDialHangsOnLostSYN documents the bug this package exists for. If it
// starts failing after an lneto upgrade, the workaround may be obsolete.
func TestStockDialHangsOnLostSYN(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	w.setDrop(dropFirstSYN())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = stackGo(w.client).Socket(ctx, "tcp", syscall.AF_INET, 1, nil, net.TCPAddrFromAddrPort(serverAddr))
	}()
	select {
	case <-done:
		t.Error("stock dial returned after a lost SYN")
	case <-time.After(5 * time.Second):
	}
	cancel()
	<-done
}

func TestDialSurvivesLostSYN(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	w.setDrop(dropFirstSYN())
	if err := exchange(New(w.client), 9*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestDeadLinkTimesOutThenRecovers(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	d := New(w.client)
	if err := exchange(d, time.Second); err != nil {
		t.Fatal("healthy link:", err)
	}
	w.setDrop(func(bool, []byte) bool { return true })
	for i := 0; i < 5; i++ {
		start := time.Now()
		if err := exchange(d, 200*time.Millisecond); err != ErrTimeout {
			t.Fatalf("attempt %d: got %v, want ErrTimeout", i, err)
		}
		if e := time.Since(start); e > time.Second {
			t.Fatalf("attempt %d took %v", i, e)
		}
	}
	w.setDrop(func(bool, []byte) bool { return false })
	if err := exchange(d, 3*time.Second); err != nil {
		t.Fatal("after recovery:", err)
	}
}

// TestLostFINFreesSlot checks that a close handshake that never completes does
// not keep the only TCP slot and starve later dials.
func TestLostFINFreesSlot(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	d := New(w.client)
	w.setDrop(func(_ bool, f []byte) bool { return tcpFlags(f)&flagFIN != 0 })
	for i := 0; i < 2; i++ {
		c, err := d.Dial(serverAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		start := time.Now()
		_ = c.Close()
		if e := time.Since(start); e > closeTimeout+time.Second {
			t.Fatalf("close took %v", e)
		}
	}
}

func TestRepeatedExchanges(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	d := New(w.client)
	for i := 0; i < 50; i++ {
		if err := exchange(d, 3*time.Second); err != nil {
			t.Fatalf("exchange %d: %v", i, err)
		}
	}
}

// TestStockSocketStaysExhausted documents the second bug: one push that dies
// with the link takes the stack's only TCP slot with it. If the outage outlasts
// the server's side of the connection, nobody ever frees the slot, and every
// later dial fails at once even though the link is back. A check for pushes that hang
// never sees this, because these return an error immediately.
func TestStockSocketStaysExhausted(t *testing.T) {
	t.Parallel()
	w := newWire(t)
	w.serve(t)
	stock := stackGo(w.client)
	dial := func() (net.Conn, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c, err := stock.Socket(ctx, "tcp", syscall.AF_INET, 1, nil, net.TCPAddrFromAddrPort(serverAddr))
		if err != nil {
			return nil, err
		}
		return c.(net.Conn), nil
	}
	c, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	w.setDrop(func(bool, []byte) bool { return true }) // link drops mid-push
	_, _ = c.Write([]byte("hi"))
	_ = c.SetDeadline(time.Now().Add(100 * time.Millisecond))
	_, _ = c.Read(make([]byte, 2)) // times out
	_ = c.Close()
	time.Sleep(4 * time.Second)                         // the server gives up on its side meanwhile
	w.setDrop(func(bool, []byte) bool { return false }) // link is back

	for i := 0; i < 3; i++ {
		if _, err := dial(); err != lneto.ErrExhausted {
			t.Fatalf("dial %d: got %v, want ErrExhausted", i, err)
		}
		time.Sleep(time.Second)
	}
}
