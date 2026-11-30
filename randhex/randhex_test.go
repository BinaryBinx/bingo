package randhex

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestStringLengths(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 31, 32, 33, batchSize/2 - 1, batchSize / 2, batchSize/2 + 1, batchSize, 65537} {
		s := String(n)
		if len(s) != n || strings.Trim(s, "0123456789abcdef") != "" {
			t.Fatalf("String(%d) returned invalid hex or length %d", n, len(s))
		}
	}
}

func TestStringNegativeLength(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected negative length to panic")
		}
	}()
	String(-1)
}

func TestExpandHex(t *testing.T) {
	var raw [256]byte
	for i := range raw {
		raw[i] = byte(i)
	}
	want := hex.EncodeToString(raw[:])
	for n := 0; n <= len(want); n++ {
		buf := make([]byte, n)
		copy(buf[n/2:], raw[:])
		expandHex(buf)
		if string(buf) != want[:n] {
			t.Fatalf("length %d: got %q, want %q", n, buf, want[:n])
		}
	}
}

func TestConcurrentBatches(t *testing.T) {
	// Keep the strings alive through many refills and compare their contents
	// afterwards, so reusing mutable storage for returned IDs is observable.
	const workers, perWorker = 8, 128
	type sample struct{ id, original string }
	var samples [workers][perWorker]sample
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range perWorker {
				id := String(31 + i%3)
				samples[w][i] = sample{id, strings.Clone(id)}
			}
		})
	}
	wg.Wait()
	seen := make(map[string]bool)
	for _, row := range samples {
		for _, s := range row {
			if s.id != s.original || seen[s.id] {
				t.Fatalf("mutated or repeated ID %q", s.id)
			}
			seen[s.id] = true
		}
	}
}

func standardString(n int) string {
	raw := make([]byte, n/2+n%2)
	rand.Read(raw)
	return hex.EncodeToString(raw)[:n]
}

func BenchmarkString(b *testing.B) {
	for _, impl := range []struct {
		name string
		fn   func(int) string
	}{{"randhex", String}, {"stdlib", standardString}} {
		for _, n := range []int{1, 31, 32, 256, 4096, 65536} {
			b.Run(impl.name+"/"+strconv.Itoa(n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					impl.fn(n)
				}
			})
		}
		b.Run(impl.name+"/parallel32", func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					impl.fn(32)
				}
			})
		})
	}
}
