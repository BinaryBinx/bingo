package middleware

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valyala/fasthttp"
)

// Include response construction with snapshots disabled. Small responses
// warm fasthttp's adaptive body pool before measuring the large response.
func BenchmarkStaticUncachedAfterSmallWarmup(b *testing.B) {
	root := b.TempDir()
	body := bytes.Repeat([]byte("x"), 64<<10)
	if err := os.WriteFile(filepath.Join(root, "asset.txt"), body, 0600); err != nil {
		b.Fatal(err)
	}
	var warm fasthttp.Response
	small := strings.Repeat("s", 128)
	for range 85000 {
		warm.SetBodyString(small)
		warm.Reset()
	}
	s, err := NewStaticHandler(root, StaticConfig{TTL: -1})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	h := s.Middleware(func(*fasthttp.RequestCtx) { b.Fatal("missing asset") })
	var c fasthttp.RequestCtx
	defer c.Response.Reset()
	c.Request.SetRequestURI("/asset.txt")
	h(&c)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		c.Response.Reset()
		h(&c)
	}
	if c.Response.IsBodyStream() || !bytes.Equal(c.Response.Body(), body) {
		b.Fatal("invalid uncached response")
	}
}

// BenchmarkStaticBodyRead measures opening and buffering a file after Stat,
// excluding response-cache hits and network transfer. The OS may cache the file.
func BenchmarkStaticBodyRead(b *testing.B) {
	for _, size := range []int{4 << 10, 128 << 10, 512 << 10} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "asset")
			if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0600); err != nil {
				b.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				f, err := os.Open(path)
				if err != nil {
					b.Fatal(err)
				}
				var c fasthttp.RequestCtx
				data, streamed, err := staticBody(&c, f, info, 1<<20)
				if err != nil || streamed || len(data) != size {
					b.Fatal("invalid buffered file", err)
				}
			}
		})
	}
}
