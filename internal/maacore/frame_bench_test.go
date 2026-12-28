package maacore

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

// Mock the native copy into Go memory, excluding capture and PNG encoding.
func frameSource(data []byte) func() (imageFunc, error) {
	get := func(_ uintptr, first *byte, capacity uint64) uint64 {
		return uint64(copy(unsafe.Slice(first, capacity), data))
	}
	return func() (imageFunc, error) { return get, nil }
}

func pngEnvelope(size int) []byte {
	data := make([]byte, size)
	copy(data, "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	binary.BigEndian.PutUint32(data[16:], Width)
	binary.BigEndian.PutUint32(data[20:], Height)
	copy(data[size-8:], "IEND\xaeB\x60\x82")
	return data
}

func BenchmarkWorkerFrame(b *testing.B) {
	a := &api{
		running: func(uintptr) uint8 { return 0 },
		getPNG:  frameSource(pngEnvelope(512 << 10)),
		getBGR:  frameSource(make([]byte, bgrLen)),
	}
	c := &Core{&instance{api: a, handle: 1, inbox: &inbox{}}}
	// Keep this file runnable on the original implementation too.
	read := c.CachedFrame
	if worker, ok := any(c).(interface{ BorrowCachedFrame(string) ([]byte, error) }); ok {
		read = worker.BorrowCachedFrame
	}
	for _, format := range []string{"png", "bgr"} {
		b.Run(format, func(b *testing.B) {
			data, err := read(format)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := read(format); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
