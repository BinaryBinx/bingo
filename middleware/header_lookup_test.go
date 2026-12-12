package middleware

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

func TestCompressWithoutHeaderNormalization(t *testing.T) {
	const strong, weak = `"v1"`, `W/"v1"`
	for _, tc := range []struct {
		name, tag, wantTag string
		reject             bool
	}{
		{"strong", strong, "", false},
		{"weak", weak, weak, false},
		{"mixed-rejection", strong, strong, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := requestContext(t, "/", nil)
			c.Request.Header.DisableNormalizing()
			c.Request.Header.Set("accept-encoding", "gzip")
			if tc.reject {
				c.Request.Header.Add("Accept-ENCODING", "gzip;q=0")
			}
			h := Compress()(func(c *fasthttp.RequestCtx) {
				c.Response.Header.DisableNormalizing()
				c.Response.Header.Set("eTaG", tc.tag)
				c.Response.Header.Set("vary", "Origin, accept-encoding")
				c.SetBodyString(strings.Repeat("x", 4096))
			})
			h(c)
			if compressed := string(c.Response.Header.ContentEncoding()) == "gzip"; compressed == tc.reject {
				t.Fatalf("unexpected gzip negotiation: compressed=%t", compressed)
			}
			if got := string(c.Response.Header.Peek("eTaG")); got != tc.wantTag {
				t.Fatalf("got ETag %q, want %q", got, tc.wantTag)
			}
			if v, count := singleResponseHeader(&c.Response.Header, "Vary"); count != 1 || v != "Origin, accept-encoding" {
				t.Fatalf("Vary lost or duplicated: %q (%d lines)", v, count)
			}
		})
	}
}

func TestStaticWithoutHeaderNormalization(t *testing.T) {
	root := t.TempDir()
	writeStaticFixture(t, root, "abcde")
	const tag = `"abc"`
	s, err := NewStaticHandler(root, StaticConfig{Immutable: true, ETag: func(os.FileInfo) string { return tag }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.Middleware(func(*fasthttp.RequestCtx) { t.Fatal("missing asset") })
	future := time.Now().UTC().Add(time.Hour).Format(http.TimeFormat)
	for _, tc := range []struct {
		name    string
		headers [][2]string
		status  int
		body    string
	}{
		{"cold", nil, 200, "abcde"},
		{"range", [][2]string{{"range", "bytes=1-2"}, {"if-range", tag}}, 206, "bc"},
		{"if-range-miss", [][2]string{{"Range", "bytes=1-2"}, {"if-RANGE", `"old"`}}, 200, "abcde"},
		{"repeated", [][2]string{{"Range", "bytes=0-1"}, {"rAnge", "bytes=1-2"}}, 200, "abcde"},
		{"none-match", [][2]string{{"If-None-Match", `"old"`}, {"if-none-match", tag}}, 304, ""},
		{"match", [][2]string{{"if-match", `"old"`}}, 412, ""},
		{"modified", [][2]string{{"if-modified-since", future}}, 304, ""},
		{"unmodified", [][2]string{{"if-unmodified-since", time.Unix(0, 0).UTC().Format(http.TimeFormat)}}, 412, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := requestContext(t, "/asset.txt", nil)
			c.Request.Header.DisableNormalizing()
			c.Response.Header.DisableNormalizing()
			c.Response.Header.Set("etag", `"old"`)
			c.Response.Header.Set("content-range", "stale")
			for _, field := range tc.headers {
				c.Request.Header.Add(field[0], field[1])
			}
			h(c)
			if c.Response.StatusCode() != tc.status || string(c.Response.Body()) != tc.body {
				t.Fatalf("got %d %q, want %d %q", c.Response.StatusCode(), c.Response.Body(), tc.status, tc.body)
			}
			if v, count := singleResponseHeader(&c.Response.Header, "ETag"); count != 1 || v != tag {
				t.Fatalf("unexpected ETag: %q (%d lines)", v, count)
			}
			if len(c.Response.Header.Peek("content-range")) != 0 {
				t.Fatal("stale Content-Range retained")
			}
		})
	}
}

func TestCORSAndAuthWithoutHeaderNormalization(t *testing.T) {
	const origin = "https://client.test"
	preflight := requestContext(t, "/", nil)
	preflight.Request.Header.DisableNormalizing()
	preflight.Request.Header.SetMethod("OPTIONS")
	preflight.Request.Header.Set("origin", origin)
	preflight.Request.Header.Set("access-control-request-METHOD", "GET")
	CORS([]string{origin}, nil, nil)(func(*fasthttp.RequestCtx) { t.Fatal("missed preflight") })(preflight)
	if preflight.Response.StatusCode() != 204 || string(preflight.Response.Header.Peek("Access-Control-Allow-Origin")) != origin {
		t.Fatal("preflight origin missing")
	}
	c := requestContext(t, "/", nil)
	c.Request.Header.DisableNormalizing()
	c.Request.Header.Set("authorization", "Bearer token")
	Auth(func(token string) bool { return token == "token" })(func(ctx *fasthttp.RequestCtx) { ctx.SetBodyString("ok") })(c)
	if string(c.Response.Body()) != "ok" {
		t.Fatal("authorization header missed")
	}
}
