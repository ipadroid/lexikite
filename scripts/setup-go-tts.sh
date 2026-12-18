#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p data/models bin
archive=data/models/kokoro-go.tar.bz2
expected=60703707bc05ccd48d60e1eb723f38b07d6e474795a0b6a588d7220400e0f7a4
checksum() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d ' ' -f1; else shasum -a 256 "$1" | cut -d ' ' -f1; fi; }
if [ ! -f "$archive" ] || [ "$(checksum "$archive")" != "$expected" ]; then
 curl -fL --retry 2 https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/kokoro-multi-lang-v1_0.tar.bz2 -o "$archive.part"
 [ "$(checksum "$archive.part")" = "$expected" ] || { echo 'Model checksum mismatch'; exit 1; }
 mv "$archive.part" "$archive"
fi
if [ ! -f data/models/kokoro-multi-lang-v1_0/model.onnx ]; then tar -xjf "$archive" -C data/models; fi
go build -o bin/wordy-tts ./cmd/tts-go
echo 'Go speech ready. Run make api. Python fallback: WORDY_TTS_PROVIDER=python make api'
