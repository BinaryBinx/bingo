package websocket

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
)

func waitManagerDrain(t *testing.T, manager *ConnectionManager) {
	t.Helper()
	select {
	case <-manager.ShutdownDone():
	case <-time.After(time.Second):
		t.Fatal("manager cleanup did not finish")
	}
}

type blockedHijacker struct {
	*httptest.ResponseRecorder
	entered, release chan struct{}
}

func (w *blockedHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	close(w.entered)
	<-w.release
	return nil, nil, errors.New("hijack interrupted")
}

func TestShutdownDeadlineWithBlockedHijacker(t *testing.T) {
	u := NewWebSocketUpgrader(nil)
	w := &blockedHijacker{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	go u.Upgrade(w, httptest.NewRequest(http.MethodGet, "/ws", nil))
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("upgrade did not reach hijacker")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- u.manager.ShutdownWithContext(ctx) }()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown with a blocked hijacker: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for the hijacker past its deadline")
	}
	select {
	case <-u.manager.ShutdownDone():
		t.Fatal("manager reported cleanup before the hijacker returned")
	default:
	}
	release()
	waitManagerDrain(t, u.manager)
}

func TestCloseNowInterruptsExistingHandshake(t *testing.T) {
	u, c, _ := reviewPair(t)
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	deadline := time.Now().Add(time.Second)
	for !c.IsClosed() {
		if time.Now().After(deadline) {
			t.Fatal("Close never started")
		}
		time.Sleep(time.Millisecond)
	}
	if u.manager.Count() != 1 {
		t.Fatal("closing connection removed before transport completion")
	}
	started := time.Now()
	c.CloseNow()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("handshake not interrupted")
	}
	if time.Since(started) > time.Second || u.manager.Count() != 0 {
		t.Fatal("force close did not finish")
	}
}

func TestManagerShutdownManyUnresponsivePeers(t *testing.T) {
	u := NewWebSocketUpgrader(nil)
	accepted := make(chan *Connection, 130)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := u.Upgrade(w, r)
		if err == nil {
			accepted <- c
		}
	}))
	defer s.Close()
	var clients []*coderws.Conn
	defer func() {
		for _, c := range clients {
			c.CloseNow()
		}
		u.manager.Shutdown(context.Background())
	}()
	for i := 0; i < 130; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), nil)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, client)
		select {
		case <-accepted:
		case <-time.After(time.Second):
			t.Fatal("upgrade not registered")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	u.manager.Shutdown(ctx)
	waitManagerDrain(t, u.manager)
	elapsed := time.Since(started)
	t.Logf("130 unresponsive peers shut down in %v", elapsed)
	if elapsed > time.Second || u.manager.Count() != 0 {
		t.Fatalf("shutdown exceeded budget: %v, count=%d", elapsed, u.manager.Count())
	}
}

func TestEncodingFailureKeepsHealthyConnection(t *testing.T) {
	u, c, client := reviewPair(t)
	if err := c.Send(make(chan int)); err == nil {
		t.Fatal("expected encoding error")
	}
	if c.IsClosed() || u.manager.Count() != 1 {
		t.Fatal("encoding error closed healthy transport")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.SendText("ok"); err != nil {
		t.Fatal(err)
	}
	_, data, err := client.Read(ctx)
	if err != nil || string(data) != "ok" {
		t.Fatalf("healthy connection unusable: %s / %v", data, err)
	}
}

func TestReadAndWriteQueueTimeoutLeaveTransportUsable(t *testing.T) {
	_, c, client := reviewPair(t)
	c.readTimeout = 10 * time.Millisecond
	c.writeTimeout = 10 * time.Millisecond
	c.readGate <- struct{}{}
	c.writeGate <- struct{}{}
	_, readErr := c.ReadText()
	writeErr := c.SendText("must not send")
	<-c.readGate
	<-c.writeGate
	if !errors.Is(readErr, context.DeadlineExceeded) || !errors.Is(writeErr, context.DeadlineExceeded) || c.IsClosed() {
		t.Fatalf("queue errors: %v / %v, closed=%v", readErr, writeErr, c.IsClosed())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := client.Write(ctx, coderws.MessageText, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	if value, err := c.ReadText(); err != nil || value != "ok" {
		t.Fatalf("queue timeout damaged transport: %q %v", value, err)
	}
}

func TestConcurrentShutdownWaitsForSameCleanup(t *testing.T) {
	u, _, _ := reviewPair(t)
	first := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	go func() { u.manager.Shutdown(ctx); close(first) }()
	deadline := time.Now().Add(time.Second)
	for !u.manager.closed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("shutdown did not start")
		}
		time.Sleep(time.Millisecond)
	}
	second := make(chan struct{})
	go func() { u.manager.Shutdown(context.Background()); close(second) }()
	select {
	case <-second:
		t.Fatal("concurrent shutdown returned during handshake")
	case <-time.After(20 * time.Millisecond):
	}
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("first shutdown stuck")
	}
	select {
	case <-second:
	case <-time.After(time.Second):
		t.Fatal("second shutdown stuck")
	}
}

func TestLaterShutdownDeadlineForcesActiveDrain(t *testing.T) {
	u, _, _ := reviewPair(t)
	first := make(chan error, 1)
	go func() { first <- u.manager.ShutdownWithContext(context.Background()) }()
	select {
	case <-u.manager.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("first caller did not start shutdown")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := u.manager.ShutdownWithContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second caller returned %v", err)
	}
	select {
	case err := <-first:
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("first caller lost the shutdown cause: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("second caller did not interrupt the outstanding close handshake")
	}
}
