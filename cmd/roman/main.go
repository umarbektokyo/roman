// Command roman serves the Roman astro photo app: API plus embedded web UI.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/server"
)

func main() {
	addr := flag.String("addr", envOr("ADDR", ":8080"), "listen address")
	dataDir := flag.String("data", envOr("DATA_DIR", "data"), "data directory: synth/, asdf/, images/")
	health := flag.Bool("healthcheck", false, "probe the running server and exit 0 if healthy")
	flag.Parse()

	if *health {
		c := http.Client{Timeout: 3 * time.Second}
		resp, err := c.Get("http://127.0.0.1" + *addr + "/healthz")
		if err != nil || resp.StatusCode != 200 {
			fmt.Fprintln(os.Stderr, "unhealthy", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	srv := server.New(
		&source.Images{Root: filepath.Join(*dataDir, "images")},
		&source.ASDFDir{Root: filepath.Join(*dataDir, "asdf"), Kind: "asdf"},
		source.NewSynthetic(filepath.Join(*dataDir, "synth")),
		&source.OpenUniverse{Root: filepath.Join(*dataDir, "openuniverse"), Client: &http.Client{Timeout: 10 * time.Minute}},
	)
	log.Printf("roman listening on %s (data: %s)", *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, srv))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
