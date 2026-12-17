// Command roman serves the Roman astro photo app: API plus embedded web UI.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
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

	loadDotEnv(".env")
	cacheGB := 20.0
	if gb, err := strconv.ParseFloat(os.Getenv("ROMAN_CACHE_GB"), 64); err == nil && gb > 0 {
		cacheGB = gb
	}
	maxVisits, _ := strconv.Atoi(os.Getenv("ROMAN_MAX_VISITS")) // 0 = the default, 4
	mast := &source.MAST{Root: filepath.Join(*dataDir, "mast"), Client: &http.Client{Timeout: 30 * time.Minute},
		Token: func() string { return os.Getenv("MAST_TOKEN") }, CacheBytes: int64(cacheGB * 1e9), MaxVisits: maxVisits}
	sources := []source.Source{
		mast,
		&source.Images{Root: filepath.Join(*dataDir, "images")},
		&source.ASDFDir{Root: filepath.Join(*dataDir, "asdf"), Kind: "asdf"},
	}
	if os.Getenv("DEMO") == "1" { // made-up and simulated data, for trying the app offline
		sources = append(sources, source.NewSynthetic(filepath.Join(*dataDir, "synth")),
			&source.OpenUniverse{Root: filepath.Join(*dataDir, "openuniverse"), Client: &http.Client{Timeout: 10 * time.Minute}})
	}
	srv := server.New(sources...)
	mast.OnDeeper = srv.Forget
	if ids := wholeIDs(os.Getenv("ROMAN_WHOLE")); len(ids) > 0 {
		log.Printf("building whole-program mosaics in the background: %s", strings.Join(ids, ", "))
		go mast.BuildWhole(context.Background(), ids)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		// A soft limit, so the runtime collects before the heap grows to
		// twice what it holds. Frames get the budget; loading an 8-filter
		// cell needs about 1 GB more while its float32 copy is alive.
		debug.SetMemoryLimit(srv.Budget() + 1<<30)
	}
	if k := os.Getenv("ROMAN_SESSION_KEY"); k != "" && len(k) < 32 {
		log.Fatal("ROMAN_SESSION_KEY must be at least 32 characters (or empty to generate one in data/social)")
	}
	page, err := web.File("feed.html")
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
		Contact:       os.Getenv("ROMAN_CONTACT"),
		Operator:      os.Getenv("ROMAN_OPERATOR"),
		Hosting:       os.Getenv("ROMAN_HOSTING"),
	})
	if err != nil {
		log.Fatal(err)
	}
	soc.Register(srv.Mux())
	log.Printf("roman listening on %s (data: %s)", *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, srv))
}

// loadDotEnv sets variables from a KEY=value file, never overriding the
// environment. For running locally; in Docker the env file is passed in.
func loadDotEnv(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if _, set := os.LookupEnv(k); !set && v != "" {
			os.Setenv(k, v)
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// wholeIDs reads ROMAN_WHOLE: "all", or dataset IDs separated by commas
// (built in source.WholeOrder, whatever order they are given in).
func wholeIDs(v string) []string {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" || v == "0" {
		return nil
	}
	if v == "all" || v == "1" {
		return source.WholeOrder
	}
	want := map[string]bool{}
	for _, id := range strings.Split(v, ",") {
		want[strings.TrimSpace(id)] = true
	}
	var out []string
	for _, id := range source.WholeOrder {
		if want[id] {
			out = append(out, id)
		}
	}
	return out
}
