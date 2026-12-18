package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestWaveEncoding(t *testing.T) {
	var out bytes.Buffer
	err := writeWAV(&out, []float32{-2, 0, 2}, 24000)
	b := out.Bytes()
	if err != nil || len(b) != 50 || string(b[:4]) != "RIFF" || binary.LittleEndian.Uint32(b[24:]) != 24000 {
		t.Fatal("invalid WAV", err)
	}
	if int16(binary.LittleEndian.Uint16(b[44:])) != -32767 || int16(binary.LittleEndian.Uint16(b[48:])) != 32767 {
		t.Fatal("clipping")
	}
	if err = validateWaveform([]float32{float32(math.NaN())}, 24000); err == nil {
		t.Fatal("NaN accepted")
	}
	if err = validateWaveform(nil, 24000); err == nil {
		t.Fatal("empty audio accepted")
	}
}
