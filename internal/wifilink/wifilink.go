//go:build esp32s3

// Package wifilink joins a WiFi network and opens TCP connections on it.
//
// It replaces espradio/netlink.Esplink, which hides the lneto stack and only
// exposes it through socket calls that can block forever (see tcpdial).
package wifilink

import (
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"time"

	"esp32-s3-ex1/internal/tcpdial"

	"github.com/soypat/lneto"
	"tinygo.org/x/espradio"
)

const pollInterval = 5 * time.Millisecond

// ErrSecurity means the network was found but its security does not match our
// settings. The usual cause is an empty passphrase for a protected network.
var ErrSecurity = errors.New("network found, but security does not match (error 210)")

// reasonIncompatibleSecurity is WIFI_REASON_NO_AP_FOUND_W_COMPATIBLE_SECURITY.
const reasonIncompatibleSecurity = espradio.Error(210)

// Link is a joined network. Create it with New, then call Connect once.
type Link struct {
	stack  *espradio.Stack
	dialer *tcpdial.Dialer
	feed   func()
	sta    espradio.STAConfig
}

// New returns an unconnected Link. feed is called between the long steps of
// Connect so a watchdog does not fire while the board is still joining.
func New(feed func()) *Link { return &Link{feed: feed} }

// Connect joins the network, retrying a few times, and gets an address by
// DHCP. The radio driver cannot be initialized twice, so if Connect fails the
// chip has to be reset before trying again.
func (l *Link) Connect(ssid, passphrase string) error {
	if err := espradio.Enable(espradio.Config{Logging: espradio.LogLevelError}); err != nil {
		return err
	}
	l.feed() // Enable turns every watchdog off; this re-arms ours.
	if err := espradio.Start(); err != nil {
		return err
	}

	l.sta = espradio.STAConfig{SSID: ssid, Password: passphrase}
	const attempts = 3
	var err error
	for i := 0; i < attempts; i++ {
		l.feed()
		err = l.Rejoin()
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return err
	}
	l.feed()

	dev, err := espradio.StartNetDev()
	if err != nil {
		return err
	}
	stack, err := espradio.NewStack(dev, espradio.StackConfig{
		Hostname:    ssid, // what Esplink used; keeps router-side names stable
		MaxUDPPorts: 2,
		MaxTCPPorts: 1,
	})
	if err != nil {
		return err
	}
	go pump(stack)

	if _, err := stack.SetupWithDHCP(espradio.DHCPConfig{}); err != nil {
		return err
	}
	l.feed()
	l.stack = stack
	l.dialer = tcpdial.New(stack.LnetoStack())
	return nil
}

// Rejoin associates with the network again after an outage, keeping the running
// TCP/IP stack and its DHCP address. It blocks for up to about 15 s.
func (l *Link) Rejoin() error {
	err := espradio.Connect(l.sta)
	if err == reasonIncompatibleSecurity {
		return ErrSecurity
	}
	return err
}

// Up reports whether Connect succeeded.
func (l *Link) Up() bool { return l.stack != nil }

// pump moves frames between the radio and the TCP/IP stack.
func pump(stack *espradio.Stack) {
	for {
		send, recv, _ := stack.RecvAndSend()
		if send == 0 && recv == 0 {
			time.Sleep(pollInterval)
			runtime.Gosched()
		}
	}
}

// Addr returns the address assigned by DHCP.
func (l *Link) Addr() netip.Addr { return l.stack.LnetoStack().Addr() }

// Dial connects to a "host:port" address. Both the name lookup and the
// connection attempt are bounded, by about timeout each.
func (l *Link) Dial(address string, timeout time.Duration) (net.Conn, error) {
	if l.stack == nil {
		return nil, errors.New("wifi not connected")
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		addr, err = l.resolve(address, timeout)
		if err != nil {
			return nil, err
		}
	}
	return l.dialer.Dial(addr, timeout)
}

func (l *Link) resolve(address string, timeout time.Duration) (netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return netip.AddrPort{}, err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	backoff := lneto.BackoffStrategy(func(uint) time.Duration { return pollInterval })
	const tries = 3
	ips, err := l.stack.LnetoStack().StackRetrying(backoff).DoLookupIP(host, timeout/tries, tries)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if len(ips) == 0 {
		return netip.AddrPort{}, errors.New("no address for " + host)
	}
	return netip.AddrPortFrom(ips[0], uint16(port)), nil
}
