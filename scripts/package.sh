#!/bin/sh
# Build a host-platform distribution. Clients need neither Python nor Go/Node.
set -eu
cd "$(dirname "$0")/.."
sh scripts/setup-go-tts.sh
sh scripts/setup-dictionary.sh
npm run build
target="release/wordy-$(go env GOOS)-$(go env GOARCH)"
mkdir -p "$target/bin/lib" "$target/data/models"
# Go's module cache contains read-only libraries; allow repeat builds of this output.
chmod -R u+w "$target/bin/lib" "$target/data/models"
go build -o "$target/wordy" ./cmd/api
case "$(go env GOOS)" in
 darwin) platform=macos; triple="$(go env GOARCH)"; [ "$triple" != amd64 ] || triple=x86_64; [ "$triple" != arm64 ] || triple=aarch64; triple="$triple-apple-darwin"; CGO_LDFLAGS='-Wl,-rpath,@executable_path/lib' go build -o "$target/bin/wordy-tts" ./cmd/tts-go ;;
 linux) platform=linux; triple="$(go env GOARCH)"; [ "$triple" != amd64 ] || triple=x86_64; [ "$triple" != arm64 ] || triple=aarch64; triple="$triple-unknown-linux-gnu"; go build -ldflags '-r $ORIGIN/lib' -o "$target/bin/wordy-tts" ./cmd/tts-go ;;
 *) echo 'This packaging script supports macOS and Linux host builds'; exit 1 ;;
esac
module=$(go list -m -f '{{.Dir}}' "github.com/k2-fsa/sherpa-onnx-go-$platform")
cp -R "$module/lib/$triple/." "$target/bin/lib/"
cp -R data/models/kokoro-multi-lang-v1_0 "$target/data/models/"
mkdir -p "$target/data/dictionary"
cp data/dictionary/ecdict.csv data/dictionary/LICENSE data/dictionary/SOURCE.txt "$target/data/dictionary/"
cp -R dist "$target/"
cp "$module/LICENSE" "$target/bin/lib/LICENSE-sherpa"
printf '#!/bin/sh\ncd "$(dirname "$0")"\nexec ./wordy\n' > "$target/start.sh"
chmod +x "$target/start.sh"
printf 'Run ./start.sh, then open http://localhost:8080\nPython, Go and Node are not needed.\n' > "$target/START.txt"
echo "Built $target (Python and personal database excluded)"
tar -czf "$target.tar.gz" -C release "$(basename "$target")"
echo "Archive: $target.tar.gz"
