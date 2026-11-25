package core

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BinaryBinx/bingo/middleware"
	"github.com/valyala/fasthttp"
)

// Run each benchmark in a separate process when comparing pool behavior.
func BenchmarkJSONLargeHTTP(b *testing.B) {
	benchmarkJSONHTTP(b, false, false)
}

func BenchmarkJSONLargeAfterSmallWarmupHTTP(b *testing.B) {
	benchmarkJSONHTTP(b, true, false)
}

func BenchmarkJSONMixedHTTP(b *testing.B) {
	benchmarkJSONHTTP(b, true, true)
}

func benchmarkJSONHTTP(b *testing.B, warmSmall, mixed bool) {
	b.Helper()
	type payload struct {
		Text string `json:"text"`
	}
	small, large := &payload{strings.Repeat("a", 128)}, &payload{strings.Repeat("a", 64<<10)}
	const jsonOverhead = len(`{"text":""}`)
	if warmSmall {
		warmSmallHTTPResponses()
	}

	cfg := DefaultConfig()
	cfg.RunMode = RunModeRelease
	app := NewApp(cfg)
	app.GET("/small", func(c *RequestContext) {
		if err := c.JSON(200, small); err != nil {
			panic(err)
		}
	})
	app.GET("/large", func(c *RequestContext) {
		if err := c.JSON(200, large); err != nil {
			panic(err)
		}
	})
	get := benchmarkHTTPClient(b, app)
	get("/large", len(large.Text)+jsonOverhead)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		path, size := "/large", len(large.Text)
		if mixed && i%20 != 0 {
			path, size = "/small", len(small.Text)
		}
		get(path, size+jsonOverhead)
	}
	b.StopTimer()
}

func warmSmallHTTPResponses() {
	// Recalibrate the same adaptive response pool that the server will use.
	var response fasthttp.Response
	body := strings.Repeat("a", 128)
	for range 85000 {
		response.SetBodyString(body)
		response.Reset()
	}
}

func BenchmarkResponseCacheHitHTTP(b *testing.B) {
	benchmarkSnapshotHitHTTP(b, false)
}

func BenchmarkStaticSnapshotHitHTTP(b *testing.B) {
	benchmarkSnapshotHitHTTP(b, true)
}

func benchmarkSnapshotHitHTTP(b *testing.B, static bool) {
	sizes := []struct {
		name  string
		bytes int
	}{{"64KiB", 64 << 10}, {"64KiBPlus11", (64 << 10) + 11}}
	for _, scenario := range []string{"Isolated", "AfterSmallWarmup"} {
		for _, size := range sizes {
			b.Run(scenario+"/"+size.name, func(b *testing.B) {
				if scenario == "AfterSmallWarmup" {
					warmSmallHTTPResponses()
				}
				cfg := DefaultConfig()
				cfg.RunMode = RunModeRelease
				app := NewApp(cfg)
				file := installSnapshotRoute(b, app, static, strings.Repeat("a", size.bytes))
				get := benchmarkHTTPClient(b, app)
				get("/large", size.bytes)
				if static {
					// Only the immutable snapshot can serve subsequent requests.
					if err := os.Remove(file); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportAllocs()
				b.SetBytes(int64(size.bytes))
				b.ResetTimer()
				for range b.N {
					header := get("/large", size.bytes)
					if !static && header.Get("X-Cache") != "HIT" {
						b.Fatal("expected a cache hit")
					}
				}
				b.StopTimer()
			})
		}
	}
}

// installSnapshotRoute returns the backing file for an immutable static snapshot.
func installSnapshotRoute(t testing.TB, app *App, static bool, body string) string {
	t.Helper()
	if !static {
		cache := middleware.NewCacheHandler(middleware.CacheConfig{Duration: time.Hour})
		t.Cleanup(func() { cache.Close() })
		app.Use(cache.Middleware)
		app.GET("/large", func(c *RequestContext) { c.SetBodyString(body) })
		return ""
	}
	root := t.TempDir()
	file := filepath.Join(root, "large")
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := middleware.NewStaticHandler(root, middleware.StaticConfig{Immutable: true, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.Close() })
	app.Use(handler.Middleware)
	return file
}

// One persistent loopback connection. net/http reads the response without
// training the server's fasthttp buffer pool.
func benchmarkHTTPClient(b *testing.B, app *App) func(string, int) http.Header {
	b.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- app.Serve(listener) }()
	b.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownErr := app.ShutdownWithContext(ctx)
		if shutdownErr != nil {
			b.Error(shutdownErr)
			_ = listener.Close()
		}
		if err := <-stopped; err != nil {
			b.Error(err)
		}
	})

	conn, err := net.DialTimeout("tcp4", listener.Addr().String(), 5*time.Second)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { conn.Close() })
	reader := bufio.NewReader(conn)
	request := &http.Request{Method: http.MethodGet}
	return func(path string, want int) http.Header {
		if _, err := io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: bingo.test\r\n\r\n"); err != nil {
			b.Fatal(err)
		}
		response, err := http.ReadResponse(reader, request)
		if err != nil {
			b.Fatal(err)
		}
		n, err := io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if err != nil {
			b.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || n != int64(want) {
			b.Fatalf("%s: status %d, body %d bytes, want %d", path, response.StatusCode, n, want)
		}
		return response.Header
	}
}
