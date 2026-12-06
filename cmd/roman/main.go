// Command roman serves the Roman astro photo app: API plus embedded web UI.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/umarbektokyo/roman/server"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dataDir := flag.String("data", "data", "data and cache directory")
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

	srv, err := server.New(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("roman listening on %s (data: %s)", *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, srv))
}
