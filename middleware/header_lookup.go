package middleware

import (
	"bytes"
	"slices"

	"github.com/valyala/fasthttp"
)

// PeekAll reuses its result slice. When normalization is disabled it also
// compares names literally, so collect matching lines in wire order instead.
func requestHeaderValues(h *fasthttp.RequestHeader, name string) [][]byte {
	if !h.NormalizingDisabled() {
		return h.PeekAll(name)
	}
	var values [][]byte
	for k, v := range h.All() {
		if bytes.EqualFold(k, []byte(name)) {
			values = append(values, bytes.Clone(v))
		}
	}
	return values
}

func requestHeaderValue(h *fasthttp.RequestHeader, name string) string {
	if !h.NormalizingDisabled() {
		return string(h.Peek(name))
	}
	for k, v := range h.All() {
		if bytes.EqualFold(k, []byte(name)) {
			return string(v)
		}
	}
	return ""
}

// Collect exact spellings before modifying a response with unnormalized names.
func responseFieldNames(h *fasthttp.ResponseHeader, name string) []string {
	var names []string
	for k := range h.All() {
		if bytes.EqualFold(k, []byte(name)) && !slices.Contains(names, string(k)) {
			names = append(names, string(k))
		}
	}
	for k := range h.Trailers() {
		if bytes.EqualFold(k, []byte(name)) && !slices.Contains(names, string(k)) {
			names = append(names, string(k))
		}
	}
	return names
}

func deleteResponseField(h *fasthttp.ResponseHeader, name string) {
	if !h.NormalizingDisabled() {
		h.Del(name)
		return
	}
	for _, spelling := range responseFieldNames(h, name) {
		h.Del(spelling)
	}
}
