package pushgateway

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAsyncCompletesWithoutBlockingCaller(t *testing.T) {
	wantErr := errors.New("push failed")
	started := make(chan struct{})
	release := make(chan struct{})

	a := NewAsync(func(string) error {
		close(started)
		<-release
		return wantErr
	})
	if !a.Start("metric 1") {
		t.Fatal("Start returned false")
	}
	<-started
	if !a.Busy() {
		t.Fatal("Busy() = false while a push is running")
	}
	if a.Start("metric 2") {
		t.Fatal("second Start should be rejected while push is running")
	}
	if done, _ := a.Poll(); done {
		t.Fatal("Poll completed before worker was released")
	}
	close(release)
	for {
		done, err := a.Poll()
		if !done {
			time.Sleep(time.Millisecond)
			continue
		}
		if !errors.Is(err, wantErr) {
			t.Fatalf("Poll error = %v, want %v", err, wantErr)
		}
		break
	}
}

func TestPushSuccess(t *testing.T) {
	url := serveOnce(t, func(conn net.Conn) {
		readRequest(t, conn)
		fmt.Fprint(conn, "HTTP/1.1 202 Accepted\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	})

	if err := New(url, dialTCP).Push("sample_metric 1"); err != nil {
		t.Fatalf("Push() error = %v", err)
	}
}

func TestPushTracesNetworkStages(t *testing.T) {
	url := serveOnce(t, func(conn net.Conn) {
		readRequest(t, conn)
		fmt.Fprint(conn, "HTTP/1.1 202 Accepted\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	})
	pusher := New(url, dialTCP)
	var stages []string
	pusher.Trace = func(stage string) {
		stages = append(stages, stage)
	}

	if err := pusher.Push("sample_metric 1"); err != nil {
		t.Fatalf("Push() error = %v", err)
	}
	want := "dial:start,dial:done,write:start,write:done,status:start,status:done,done"
	if got := strings.Join(stages, ","); got != want {
		t.Fatalf("trace stages = %q, want %q", got, want)
	}
}

func TestPushTimesOutWhenServerNeverAnswers(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	url := serveOnce(t, func(conn net.Conn) {
		readRequest(t, conn)
		<-release
	})
	pusher := New(url, dialTCP)
	pusher.Timeout = 50 * time.Millisecond

	if err := pusher.Push("sample_metric 1"); err == nil {
		t.Fatal("Push() error = nil, want timeout")
	}
}

func TestPushReportsErrorStatus(t *testing.T) {
	url := serveOnce(t, func(conn net.Conn) {
		readRequest(t, conn)
		fmt.Fprint(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
	})
	if err := New(url, dialTCP).Push("sample_metric 1"); !errors.Is(err, ErrStatus) || !strings.Contains(err.Error(), "400") {
		t.Fatalf("Push() error = %v, want a 400 error", err)
	}
}

func dialTCP(address string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("tcp", address, timeout)
}

func serveOnce(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		handle(conn)
	}()
	return "http://" + listener.Addr().String() + "/metrics/job/test"
}

func readRequest(t *testing.T, conn net.Conn) {
	t.Helper()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Errorf("ReadString() error = %v", err)
			return
		}
		if strings.TrimSpace(line) == "" {
			return
		}
	}
}
