package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"testing"
)

func oldWAV(samples []float32, rate int) ([]byte, error) {
	if len(samples) == 0 || rate < 8000 || len(samples) > 5<<20 {
		return nil, fmt.Errorf("invalid waveform")
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(samples)*2))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint32(rate))
	binary.Write(&b, binary.LittleEndian, uint32(rate*2))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(samples)*2))
	for _, v := range samples {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, fmt.Errorf("non-finite waveform")
		}
		v = max(-1, min(1, v))
		binary.Write(&b, binary.LittleEndian, int16(math.Round(float64(v)*32767)))
	}
	return b.Bytes(), nil
}

func BenchmarkCompareWAV(b *testing.B) {
	for _, n := range []int{24000, 720000} {
		samples := make([]float32, n)
		for i := range samples {
			samples[i] = float32(math.Sin(float64(i) * 0.11))
		}
		var out bytes.Buffer
		before, _ := oldWAV(samples, 24000)
		if err := writeWAV(&out, samples, 24000); err != nil || !bytes.Equal(before, out.Bytes()) {
			b.Fatal("WAV mismatch")
		}
		b.Run(fmt.Sprintf("%d/old", n), func(b *testing.B) {
			b.SetBytes(int64(n * 2))
			for b.Loop() {
				_, _ = oldWAV(samples, 24000)
			}
		})
		b.Run(fmt.Sprintf("%d/new", n), func(b *testing.B) {
			b.SetBytes(int64(n * 2))
			for b.Loop() {
				_ = validateWaveform(samples, 24000)
				_ = writeWAV(io.Discard, samples, 24000)
			}
		})
	}
}
