.PHONY: demo dev test build synth fmt wasm

dev: wasm
	go run ./cmd/roman -addr :8080 -data data

demo: wasm # with made-up and simulated data, no MAST token needed
	DEMO=1 go run ./cmd/roman -addr :8080 -data data

test:
	@test -z "$$(gofmt -l .)" || (gofmt -l .; echo "gofmt needed"; exit 1)
	go vet ./...
	GOOS=js GOARCH=wasm go vet ./cmd/romanwasm
	go test ./...

# the browser's full-resolution export (cmd/romanwasm), embedded with web/
wasm:
	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/wasm/fullres.wasm ./cmd/romanwasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" web/wasm/

build: wasm
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/roman ./cmd/roman

synth:
	go run ./tools/synth -out data/synth

fmt:
	gofmt -w .
