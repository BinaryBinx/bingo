// Package randhex 生成指定长度的小写十六进制随机字符串。
package randhex

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"unsafe"
)

const batchSize = 512 // 每次批量生成的十六进制字符数。
const digits = "0123456789abcdef"

var hexPairs = func() [256]uint16 {
	var table [256]uint16
	for i := range table {
		table[i] = uint16(digits[i>>4]) | uint16(digits[i&15])<<8
	}
	return table
}()

var batches = sync.Pool{New: func() any { return new(string) }}

// String 使用 crypto/rand 生成恰好 n 个均匀分布的小写十六进制字符。
// 支持并发调用。n 为 0 时返回空串，n 为负数时 panic。
// 长度不超过 256 的结果共享不可变的 512 字节数据块，以分摊随机读取和内存分配。
func String(n int) string {
	if n == 0 {
		return ""
	}
	if n < 0 {
		panic("randhex: negative length")
	}
	if n > batchSize/2 {
		return randomString(n)
	}

	remaining := batches.Get().(*string)
	if len(*remaining) < n {
		*remaining = randomString(batchSize)
	}
	s := (*remaining)[:n]
	*remaining = (*remaining)[n:]
	batches.Put(remaining)
	return s
}

func randomString(n int) string {
	buf := make([]byte, n)
	rand.Read(buf[n/2:])
	expandHex(buf)
	// 此后只有字符串持有这块内存。池中也只保存字符串，任何调用方都无法再写入 buf。
	return unsafe.String(unsafe.SliceData(buf), n)
}

func expandHex(buf []byte) {
	pairs := len(buf) / 2
	// 随机字节位于后半段，向前遍历并展开时只会覆盖已经读取的字节。
	raw := buf[pairs:]
	for i, b := range raw[:pairs] {
		binary.LittleEndian.PutUint16(buf[2*i:], hexPairs[b])
	}
	if len(buf)%2 != 0 {
		buf[len(buf)-1] = digits[raw[pairs]>>4]
	}
}
