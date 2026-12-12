package middleware

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/valyala/fasthttp"
)

const (
	cacheHeaderPoolEntries = 64
	cacheHeaderPoolBytes   = 16 << 10
	cacheHeaderPoolFields  = 256
)

// Header snapshots are scratch space shared across caches, not retained response
// entries. A bounded non-blocking pool caps idle storage at 64 objects, each with
// at most 16 KiB of bytes and 256 field indexes. Oversized snapshots are discarded.
// No RequestCtx, request buffer or hidden fasthttp high-water allocation is kept.
var requestHeaderSnapshots = make(cacheHeaderPool, cacheHeaderPoolEntries)

type cacheHeaderPool chan *cacheRequestHeaders

func (p cacheHeaderPool) get() *cacheRequestHeaders {
	select {
	case snapshot := <-p:
		return snapshot
	default:
		return new(cacheRequestHeaders)
	}
}

func (p cacheHeaderPool) put(snapshot *cacheRequestHeaders) {
	if cap(snapshot.data) > cacheHeaderPoolBytes || cap(snapshot.fields) > cacheHeaderPoolFields {
		return
	}
	snapshot.data = snapshot.data[:0]
	snapshot.fields = snapshot.fields[:0]
	select {
	case p <- snapshot:
	default: // Keep request completion independent of other pool users.
	}
}

// Offsets into one owned byte slice preserve repeated/empty fields and spelling
// without allocating two separate byte slices for every request header. The
// previous field's valueEnd is the next field's start.
type cacheRequestField struct{ keyEnd, valueEnd int }

type cacheRequestHeaders struct {
	data   []byte
	fields []cacheRequestField
}

func (s *cacheRequestHeaders) copyFrom(h *fasthttp.RequestHeader) {
	s.data, s.fields = s.data[:0], s.fields[:0]
	for key, value := range h.All() {
		s.data = append(s.data, key...)
		keyEnd := len(s.data)
		s.data = append(s.data, value...)
		s.fields = append(s.fields, cacheRequestField{keyEnd, len(s.data)})
	}
}

type variantMatch struct{ field, start, end int }

// Read the header list once. All's arguments are borrowed for one iteration,
// so copy only selected values, using stack space for common requests.
func cacheVariant(fields []string, h *fasthttp.RequestHeader) string {
	if len(fields) == 0 {
		return ""
	}
	data := make([]byte, 0, 512)
	matches := make([]variantMatch, 0, 16)
	search := len(fields) > 2 && slices.IsSorted(fields)
	for name, value := range h.All() {
		if field := variantField(fields, name, search); field >= 0 {
			start := len(data)
			data = append(data, value...)
			matches = append(matches, variantMatch{field, start, len(data)})
		}
	}
	return variantKey(fields, data, matches)
}

func (s *cacheRequestHeaders) variant(fields []string) string {
	matches := make([]variantMatch, 0, 16)
	search := len(fields) > 2 && slices.IsSorted(fields)
	start := 0
	for _, item := range s.fields {
		if field := variantField(fields, s.data[start:item.keyEnd], search); field >= 0 {
			matches = append(matches, variantMatch{field, item.keyEnd, item.valueEnd})
		}
		start = item.valueEnd
	}
	return variantKey(fields, s.data, matches)
}

// Vary and CoalesceHeaders use sorted lowercase ASCII tokens. For short
// schemas direct comparisons are cheaper than folding the name first.
func variantField(fields []string, name []byte, search bool) int {
	if !search {
		for i, field := range fields {
			if bytes.EqualFold(name, []byte(field)) {
				return i
			}
		}
		return -1
	}
	var scratch [64]byte
	lower := scratch[:0]
	for _, c := range name {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		lower = append(lower, c)
	}
	if i, ok := slices.BinarySearch(fields, string(lower)); ok {
		return i
	}
	return -1
}

// Group by schema position without changing the order of repeated lines.
// Length frames distinguish empty and missing fields even with delimiters in
// the values. The resulting string owns its bytes after snapshot pool reuse.
func variantKey(fields []string, data []byte, matches []variantMatch) string {
	slices.SortStableFunc(matches, func(a, b variantMatch) int { return cmp.Compare(a.field, b.field) })
	size := 0
	for _, field := range fields {
		size += cacheVariantFrameLen(len(field)) + 1 // trailing semicolon
	}
	for _, match := range matches {
		size += cacheVariantFrameLen(match.end - match.start)
	}
	var key strings.Builder
	key.Grow(size)
	for i, field := range fields {
		writeCacheVariantFrame(&key, []byte(field))
		for len(matches) > 0 && matches[0].field == i {
			m := matches[0]
			writeCacheVariantFrame(&key, data[m.start:m.end])
			matches = matches[1:]
		}
		key.WriteByte(';')
	}
	return key.String()
}

func cacheVariantFrameLen(n int) int {
	size := n + 2 // first length digit and colon
	for n >= 10 {
		n /= 10
		size++
	}
	return size
}

func writeCacheVariantFrame(key *strings.Builder, value []byte) {
	var buf [20]byte
	key.Write(strconv.AppendInt(buf[:0], int64(len(value)), 10))
	key.WriteByte(':')
	key.Write(value)
}
