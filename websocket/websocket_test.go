package websocket

import (
	"context"
	"testing"
	"time"
)

func TestManagerAddRequiresLiveConnection(t *testing.T) {
	u := testUpgrader(t)
	m := u.manager
	if m.Add(nil) || m.Add(new(Connection)) || m.Add(&Connection{manager: m, id: "incomplete"}) || m.Count() != 0 {
		t.Fatal("accepted an uninitialized connection")
	}
	if err := m.BroadcastTextContext(t.Context(), "empty"); err != nil {
		t.Fatal(err)
	}
	conn, _ := testPair(t, u)
	if m.Add(conn) || testUpgrader(t).manager.Add(conn) {
		t.Fatal("accepted a duplicate or foreign connection")
	}
	m.Remove(conn.ID())
	if !m.Add(conn) || m.Count() != 1 {
		t.Fatal("failed to re-register a live connection")
	}
	conn.CloseNow()
	if m.Add(conn) || m.Count() != 0 {
		t.Fatal("re-registered a closed connection")
	}
}

// TestManagerRejectsAddAfterShutdown Shutdown 后不得再接受新连接
func TestManagerRejectsAddAfterShutdown(t *testing.T) {
	u := testUpgrader(t)
	m := u.manager
	_, peer := testPair(t, u)
	peer.CloseRead(t.Context())
	c2, _ := testPair(t, u)
	m.Remove(c2.ID())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.Shutdown(ctx)

	if m.Add(c2) {
		t.Fatal("expected add to fail after shutdown")
	}
	if m.Count() != 0 {
		t.Fatalf("expected all connections cleared, got %d", m.Count())
	}
}

// TestManagerShutdownBounded Shutdown 应在期限内完成，不因串行关闭握手拖住退出
func TestManagerShutdownBounded(t *testing.T) {
	u := testUpgrader(t)
	m := u.manager
	for i := 0; i < 40; i++ {
		_, peer := testPair(t, u)
		peer.CloseRead(t.Context())
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m.Shutdown(ctx)

	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("shutdown took too long: %v", elapsed)
	}
	if m.Count() != 0 {
		t.Fatalf("expected connections cleared, got %d", m.Count())
	}
}

// TestManagerShutdownIdempotent 重复 Shutdown 是幂等的且快速返回
func TestManagerShutdownIdempotent(t *testing.T) {
	m := NewConnectionManager()
	m.Shutdown(context.Background())

	done := make(chan struct{})
	go func() {
		m.Shutdown(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second shutdown must return immediately")
	}
}
