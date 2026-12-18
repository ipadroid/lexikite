// Native Go speech worker. The HTTP contract also supports the retained Python worker.
package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func validateWaveform(samples []float32, rate int) error {
	if len(samples) == 0 || rate < 8000 || len(samples) > 5<<20 {
		return fmt.Errorf("invalid waveform")
	}
	for _, sample := range samples {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
			return fmt.Errorf("non-finite waveform")
		}
	}
	return nil
}

func writeWAV(w io.Writer, samples []float32, rate int) error {
	header := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
	size := uint32(len(samples) * 2)
	binary.LittleEndian.PutUint32(header[4:], 36+size)
	binary.LittleEndian.PutUint32(header[24:], uint32(rate))
	binary.LittleEndian.PutUint32(header[28:], uint32(rate*2))
	binary.LittleEndian.PutUint32(header[40:], size)
	if _, err := w.Write(header); err != nil {
		return err
	}
	var chunk [8192]byte
	for start := 0; start < len(samples); start += len(chunk) / 2 {
		block := samples[start:min(start+len(chunk)/2, len(samples))]
		for i, sample := range block {
			clamped := max(-1, min(1, sample))
			binary.LittleEndian.PutUint16(chunk[i*2:], uint16(int16(math.Round(float64(clamped)*32767))))
		}
		if _, err := w.Write(chunk[:len(block)*2]); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	models := flag.String("models", "data/models/kokoro-multi-lang-v1_0", "Kokoro model directory")
	addr := flag.String("addr", "127.0.0.1:8861", "listen address")
	flag.Parse()
	for _, file := range []string{"model.onnx", "voices.bin", "tokens.txt", "lexicon-us-en.txt", "espeak-ng-data"} {
		if _, err := os.Stat(filepath.Join(*models, file)); err != nil {
			log.Fatal(err)
		}
	}
	var config sherpa.OfflineTtsConfig
	config.Model.NumThreads = 2
	config.Model.Provider = "cpu"
	config.MaxNumSentences = 1
	config.Model.Kokoro.Model = filepath.Join(*models, "model.onnx")
	config.Model.Kokoro.Voices = filepath.Join(*models, "voices.bin")
	config.Model.Kokoro.Tokens = filepath.Join(*models, "tokens.txt")
	config.Model.Kokoro.DataDir = filepath.Join(*models, "espeak-ng-data")
	config.Model.Kokoro.Lexicon = filepath.Join(*models, "lexicon-us-en.txt")
	config.Model.Kokoro.Lang = "en-us"
	config.Model.Kokoro.LengthScale = 1
	engine := sherpa.NewOfflineTts(&config)
	if engine == nil {
		log.Fatal("cannot load Kokoro")
	}
	defer sherpa.DeleteOfflineTts(engine)
	var lock sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ready":true,"voice":"af_heart","provider":"go-sherpa","model":"kokoro-1.0"}`)
	})
	mux.HandleFunc("POST /synthesize", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Text  string  `json:"text"`
			Speed float32 `json:"speed"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil || strings.TrimSpace(input.Text) == "" || len([]rune(input.Text)) > 300 || (input.Speed != 1 && input.Speed != 0.8) {
			http.Error(w, "invalid text or speed", 400)
			return
		}
		if !lock.TryLock() {
			http.Error(w, "speech worker busy", http.StatusServiceUnavailable)
			return
		}
		defer lock.Unlock()
		if r.Context().Err() != nil {
			return
		}
		audio := engine.Generate(input.Text, 3, input.Speed)
		if audio == nil {
			http.Error(w, "synthesis failed", 500)
			return
		}
		if err := validateWaveform(audio.Samples, audio.SampleRate); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", fmt.Sprint(44+len(audio.Samples)*2))
		_ = writeWAV(w, audio.Samples, audio.SampleRate)
	})
	log.Printf("Go Kokoro ready: af_heart at %s", *addr)
	server := http.Server{Addr: *addr, Handler: internalOnly(mux), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	log.Fatal(server.ListenAndServe())
}
