.PHONY: demo dev test build synth fmt

dev:
	go run ./cmd/roman -addr :8080 -data data

demo: # with made-up and simulated data, no MAST token needed
	DEMO=1 go run ./cmd/roman -addr :8080 -data data

test:
	@test -z "$$(gofmt -l .)" || (gofmt -l .; echo "gofmt needed"; exit 1)
	go vet ./...
	go test ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/roman ./cmd/roman

synth:
	go run ./tools/synth -out data/synth

fmt:
	gofmt -w .
