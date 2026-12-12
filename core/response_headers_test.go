package core

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BinaryBinx/bingo/middleware"
	"github.com/BinaryBinx/bingo/websocket"
	coderws "github.com/coder/websocket"
	"github.com/valyala/fasthttp"
)

func TestHandlerRecoveryCancelsWebSocketUpgrade(t *testing.T) {
	app := reviewLatestApp(t)
	upgrader := app.GetWebSocketUpgrader()
	var entered atomic.Bool
	app.GET("/", func(c *RequestContext) {
		err := upgrader.UpgradeFastHTTP(c.RequestCtx, func(conn *websocket.Connection) {
			entered.Store(true)
			conn.CloseNow()
		})
		if err != nil {
			t.Errorf("schedule upgrade: %v", err)
		}
		panic("after scheduling upgrade")
	})
	url := servePhaseApp(t, app)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	peer, resp, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), nil)
	if peer != nil {
		peer.CloseNow()
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusInternalServerError || entered.Load() {
		t.Fatalf("unexpected upgrade after panic: response=%v err=%v entered=%t", resp, err, entered.Load())
	}
}

func TestHandlerRecoveryRestoresBody(t *testing.T) {
	app := reviewLatestApp(t)
	app.GET("/", func(c *RequestContext) {
		c.Response.SkipBody = true
		panic("before writing body")
	})
	url := servePhaseApp(t, app)
	client := http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusInternalServerError || string(body) != "Internal Server Error" {
		t.Fatalf("status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
}

func TestRequestLoggingUsesInitialRunMode(t *testing.T) {
	app := reviewLatestApp(t)
	var log bytes.Buffer
	app.logger.logger.SetOutput(&log)
	app.SetRunMode(RunModeRelease)
	app.GET("/", func(c *RequestContext) {
		if app.IsDebug() {
			app.SetRunMode(RunModeRelease)
		} else {
			app.SetRunMode(RunModeDebug)
		}
		c.String(200, "done")
	})
	for _, wantLog := range []bool{false, true} {
		log.Reset()
		var req fasthttp.Request
		req.SetRequestURI("/")
		var ctx fasthttp.RequestCtx
		ctx.Init(&req, nil, nil)
		app.handleRequest(&ctx)
		ctx.Response.Reset()
		if strings.Contains(log.String(), "GET / ") != wantLog {
			t.Fatalf("want request log=%t, got %q", wantLog, log.String())
		}
	}
}

func TestHandlerRecoveryDropsOldIntegrityHeaders(t *testing.T) {
	app := reviewLatestApp(t)
	app.GET("/", func(c *RequestContext) {
		c.SetHeader("Content-Digest", "old")
		c.SetHeader("Signature", "old")
		panic("after signing")
	})
	var c fasthttp.RequestCtx
	defer c.Response.Reset()
	c.Request.SetRequestURI("/")
	app.handleRequest(&c)
	if c.Response.StatusCode() != 500 || len(c.Response.Header.Peek("Content-Digest")) != 0 || len(c.Response.Header.Peek("Signature")) != 0 {
		t.Fatal("invalid recovery response")
	}
}

func TestSetHeaderPublishesTimeoutMetadata(t *testing.T) {
	app := reviewLatestApp(t)
	app.Use(middleware.Timeout(20 * time.Millisecond))
	release, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer func() { once.Do(func() { close(release) }); <-done }()
	app.GET("/", func(c *RequestContext) {
		defer close(done)
		c.SetHeader("X-Request-ID", "core-request")
		c.SetHeader("Access-Control-Allow-Origin", "https://client.test")
		c.SetHeader("Content-Digest", "not-safe")
		<-release
	})
	uri := servePhaseApp(t, app)
	var req fasthttp.Request
	var resp fasthttp.Response
	defer resp.Reset()
	req.SetRequestURI(uri)
	req.Header.SetConnectionClose()
	if err := fasthttp.DoTimeout(&req, &resp, time.Second); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != 408 || string(resp.Header.Peek("X-Request-ID")) != "core-request" || string(resp.Header.Peek("Access-Control-Allow-Origin")) != "https://client.test" || len(resp.Header.Peek("Content-Digest")) != 0 {
		t.Fatal("invalid timeout metadata")
	}
}
