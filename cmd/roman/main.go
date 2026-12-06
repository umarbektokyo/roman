// Command roman serves the Roman astro photo app: API plus embedded web UI.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/server"
	"github.com/umarbektokyo/roman/social"
	"github.com/umarbektokyo/roman/web"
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
	if k := os.Getenv("ROMAN_SESSION_KEY"); k != "" && len(k) < 32 {
		log.Fatal("ROMAN_SESSION_KEY must be at least 32 characters (or empty to generate one in data/social)")
	}
	page, err := fs.ReadFile(web.FS, "feed.html")
	if err != nil {
		log.Fatal(err)
	}
	soc, err := social.New(social.Config{
		Dir:           filepath.Join(*dataDir, "social"),
		Key:           []byte(os.Getenv("ROMAN_SESSION_KEY")),
		Admin:         os.Getenv("ROMAN_ADMIN"),
		AdminPassword: os.Getenv("ROMAN_ADMIN_PASSWORD"),
		Render:        srv.RenderRecipe,
		Page:          page,
	})
	if err != nil {
		log.Fatal(err)
	}
	soc.Register(srv.Mux())
	log.Printf("roman listening on %s (data: %s)", *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, srv))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
