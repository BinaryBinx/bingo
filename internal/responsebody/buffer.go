// Package responsebody copies buffered responses into storage owned by the request.
package responsebody

import (
	"context"

	"github.com/BinaryBinx/bingo/internal/requestcontext"
	"github.com/valyala/fasthttp"
)

const (
	minBodySize = 32 << 10
	maxBodySize = 256 << 10
	sizeStep    = 8 << 10
)

// Keep large wire buffers out of fasthttp's adaptive pool, whose retention
// depends on the sizes of neighboring responses. The idle cap is 8 MiB across
// all Apps and does not depend on the number of open connections.
var buffers = make(chan *buffer, 32)

type poolKey struct{}
type pendingKey struct{}
type recycleKey struct{}

// The marker is not a closer. Middleware may clear request values while the
// response is still live. Only the top-level handler registers the closer.
type pendingBody struct{ buffer *buffer }

type buffer struct {
	data     []byte
	response *fasthttp.Response // armed only after the middleware chain returns
}

// WithPool enables reuse for an App that calls Arm after all middleware returns.
// Its child request deadlines inherit the setting without a per-request allocation.
func WithPool(parent context.Context) context.Context {
	return context.WithValue(parent, poolKey{}, true)
}

// SetCopy gives the response a mutable copy even when src is a shared snapshot.
func SetCopy(ctx *fasthttp.RequestCtx, src []byte) {
	if len(src) < minBodySize || len(src) > maxBodySize || ctx.Conn() == nil ||
		ctx.Response.KeepBodyBuffer || requestcontext.From(ctx).Value(poolKey{}) == nil {
		ctx.Response.SetBody(src)
		return
	}

	var body *buffer
	select {
	case body = <-buffers:
	default:
		body = new(buffer)
	}
	if cap(body.data) < len(src) {
		// Round up so nearby response sizes reuse the same storage and small
		// appends by middleware can fit without detaching the buffer.
		size := (len(src) + sizeStep - 1) &^ (sizeStep - 1)
		body.data = make([]byte, 0, size)
	}
	body.data = body.data[:len(src)]
	copy(body.data, src)
	_ = ctx.Response.CloseBodyStream()
	ctx.Response.SwapBody(body.data)
	ctx.SetUserValue(pendingKey{}, pendingBody{body})
}

// Arm registers recycling on normal handler return, once the final response is known.
func Arm(ctx *fasthttp.RequestCtx) {
	if pending, ok := ctx.UserValue(pendingKey{}).(pendingBody); ok {
		pending.buffer.response = &ctx.Response
		// Register after middleware's own closers, so they can still observe
		// the response that was sent before its body is detached.
		ctx.SetUserValue(recycleKey{}, pending.buffer)
	}
}

func (b *buffer) Close() error {
	// fasthttp closes request user values after writing the response, before
	// it resets the response body.
	resp := b.response
	b.response = nil
	if resp == nil || resp.IsBodyStream() {
		return nil
	}
	// Middleware may replace, expand or move the original body. Reclaim only
	// our own allocation, never a replacement or somebody else's stream.
	if body := resp.Body(); len(body) == 0 || &body[0] != &b.data[0] {
		return nil
	}
	owned := resp.SwapBody(nil)
	if len(owned) == 0 || &owned[0] != &b.data[0] || cap(owned) > maxBodySize {
		return nil
	}
	b.data = owned[:0]
	select {
	case buffers <- b:
	default:
	}
	return nil
}
