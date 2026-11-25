package responsebody

import (
	"bytes"
	"context"
	"testing"

	"github.com/BinaryBinx/bingo/internal/requestcontext"
	"github.com/valyala/fasthttp"
)

func TestRewriteReusesOnlyResponseOwnedStorage(t *testing.T) {
	first := bytes.Repeat([]byte{'a'}, 64<<10)
	second := bytes.Repeat([]byte{'b'}, len(first)-1)
	for _, mode := range []string{"owned", "grown", "moved", "raw", "stream"} {
		t.Run(mode, func(t *testing.T) {
			var ctx fasthttp.RequestCtx
			var req fasthttp.Request
			ctx.Init(&req, nil, nil)
			defer ctx.Response.Reset()
			requestcontext.Set(&ctx, WithPool(context.Background()))
			SetCopy(&ctx, first)
			original := ctx.Response.Body()
			next := second
			switch mode {
			case "grown":
				next = bytes.Repeat([]byte{'c'}, 192<<10)
			case "moved", "raw":
				original = ctx.Response.SwapBody(nil)
				if mode == "raw" {
					ctx.Response.SetBodyRaw(original)
				}
			case "stream":
				ctx.Response.SetBodyStream(unreadStream{t}, -1)
			}
			SetCopy(&ctx, next)
			got := ctx.Response.Body()
			if !bytes.Equal(got, next) || &got[0] == &next[0] {
				t.Fatal("replacement did not produce an independent response body")
			}
			if mode == "owned" && &got[0] != &original[0] {
				t.Fatal("rewrite discarded a sufficiently large owned buffer")
			}
			Arm(&ctx)
			ctx.Request.Reset()
			if len(ctx.Response.Body()) != 0 {
				t.Fatal("final response buffer was not recycled")
			}
			if (mode == "moved" || mode == "raw") && !bytes.Equal(original, first) {
				t.Fatal("rewrite modified the previously transferred buffer")
			}
		})
	}
}

type unreadStream struct{ t *testing.T }

func (s unreadStream) Read([]byte) (int, error) {
	s.t.Fatal("replacing the stream read from it")
	return 0, nil
}
