package main

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/BinaryBinx/bingo/core"
	"github.com/fasthttp/websocket"
)

func TestReviewConcurrentChat(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.RunMode = core.RunModeTest
	app := core.NewApp(cfg)
	room := NewChatRoom(app)
	app.GET("/ws", room.HandleWebSocket)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Serve(ln)
	defer app.Shutdown()
	const clientCount, messages = 3, 20
	var clients [clientCount]*websocket.Conn
	for i := range clients {
		conn, _, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/ws", nil)
		if err != nil {
			t.Fatalf("client %d dial: %v", i, err)
		}
		clients[i] = conn
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("client %d set welcome deadline: %v", i, err)
		}
		for {
			var welcome ChatMessage
			if err := conn.ReadJSON(&welcome); err != nil {
				t.Fatalf("client %d read welcome: %v", i, err)
			}
			if welcome.Type == "system" {
				break // The room has registered this client and started its writer.
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	var wg sync.WaitGroup
	for i, conn := range clients {
		wg.Go(func() {
			if err := conn.SetWriteDeadline(deadline); err != nil {
				t.Errorf("client %d set write deadline: %v", i, err)
				return
			}
			for n := range messages {
				if err := conn.WriteJSON(ChatMessage{Type: "message", Message: fmt.Sprintf("%d/%d", i, n)}); err != nil {
					t.Errorf("client %d write message %d: %v", i, n, err)
					return
				}
			}
		})
		wg.Go(func() {
			if err := conn.SetReadDeadline(deadline); err != nil {
				t.Errorf("client %d set read deadline: %v", i, err)
				return
			}
			want := make(map[string]bool)
			for sender := range clients {
				if sender != i {
					for n := range messages {
						want[fmt.Sprintf("%d/%d", sender, n)] = true
					}
				}
			}
			for len(want) > 0 {
				var msg ChatMessage
				if err := conn.ReadJSON(&msg); err != nil {
					t.Errorf("client %d read with %d messages outstanding: %v", i, len(want), err)
					return
				}
				if msg.Type == "message" {
					if !want[msg.Message] {
						t.Errorf("client %d received unexpected or duplicate message %q", i, msg.Message)
						return
					}
					delete(want, msg.Message)
				}
			}
		})
	}
	wg.Wait()
}
