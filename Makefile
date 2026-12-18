.PHONY: dev web api setup-tts setup-go-tts setup-dictionary package test test-tts test-go-tts security
security:
	npm audit
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
setup-go-tts:
	sh scripts/setup-go-tts.sh
package:
	sh scripts/package.sh
setup-dictionary:
	sh scripts/setup-dictionary.sh
test-tts:
	python3 scripts/check-tts.py
test-go-tts:
	node scripts/check-go-tts.mjs
setup-tts:
	python3 scripts/setup-tts.py
test:
	go test ./...
	npm test
	npm run build
dev:
	@echo "Run 'make api' and 'make web' in separate terminals."
web:
	npm run dev
api:
	go run ./cmd/api
