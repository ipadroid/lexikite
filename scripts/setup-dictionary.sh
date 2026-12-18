#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p data/dictionary
revision=39cfb9672c0906b63569e0453c2e6abfb9ab182a
expected=d1ecbdf9ee2b920afb6f430ca6b6bb9f559588cf0dff86e04bd255f9390843cc
checksum() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d ' ' -f1; else shasum -a 256 "$1" | cut -d ' ' -f1; fi; }
file=data/dictionary/ecdict.csv
if [ ! -f "$file" ] || [ "$(checksum "$file")" != "$expected" ]; then
 curl -fL --retry 2 "https://raw.githubusercontent.com/skywind3000/ECDICT/$revision/ecdict.csv" -o "$file.part"
 [ "$(checksum "$file.part")" = "$expected" ] || { echo 'Dictionary checksum mismatch'; exit 1; }
 mv "$file.part" "$file"
fi
curl -fsSL "https://raw.githubusercontent.com/skywind3000/ECDICT/$revision/LICENSE" -o data/dictionary/LICENSE
printf 'ECDICT offline English-Chinese dictionary\nSource: https://github.com/skywind3000/ECDICT\nRevision: %s\nSHA256: %s\nPhonetics are mostly British; speech uses the selected Kokoro voice.\n' "$revision" "$expected" > data/dictionary/SOURCE.txt
echo 'Offline dictionary ready; the Go API indexes it on first startup.'
