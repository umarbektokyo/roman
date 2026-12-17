//go:build !(js && wasm)

package main

import "fmt"

func main() {
	fmt.Println("romanwasm runs in the browser: GOOS=js GOARCH=wasm go build -o web/wasm/fullres.wasm ./cmd/romanwasm (make wasm)")
}
