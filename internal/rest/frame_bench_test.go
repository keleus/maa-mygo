package rest

import "testing"

func BenchmarkFrameFromBGR(b *testing.B) {
	frame := make([]byte, frameWidth*frameHeight*3)
	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := frameFromBGR(frame); err != nil {
			b.Fatal(err)
		}
	}
}
