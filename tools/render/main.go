// Command render runs the full pipeline on a dataset region and writes a PNG.
// Handy for tuning defaults without the browser.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
)

func main() {
	ds := flag.String("dataset", "synth-nebula", "dataset id")
	region := flag.String("region", "mosaic", "region id")
	out := flag.String("o", "out.png", "output PNG")
	bits := flag.Int("bits", 8, "8 or 16")
	data := flag.String("data", "data", "data dir")
	recipe := flag.String("recipe", "", "JSON params overriding auto (optional)")
	flag.Parse()

	reg := source.NewRegistry(source.NewSynthetic(*data+"/synth"), &source.ASDFDir{Root: *data + "/asdf"},
		&source.MAST{Root: *data + "/mast", Client: &http.Client{Timeout: 30 * time.Minute}, Token: func() string { return os.Getenv("MAST_TOKEN") }})
	t := time.Now()
	fr, err := reg.Fetch(context.Background(), *ds, *region, nil)
	if err != nil {
		log.Fatal(err)
	}
	t1 := time.Now()
	p := pipeline.Prepare(fr)
	par := pipeline.Auto(p)
	if *recipe != "" {
		if err := json.Unmarshal([]byte(*recipe), &par); err != nil {
			log.Fatal(err)
		}
	}
	t2 := time.Now()
	img := pipeline.Render(p, par)
	t3 := time.Now()
	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := export.PNG(f, export.RGB{W: img.W, H: img.H, Pix: img.Pix}, *bits, map[string]string{"Credit": fr.Dataset.Credit}); err != nil {
		log.Fatal(err)
	}
	b, _ := json.Marshal(par)
	log.Printf("fetch %v prepare %v render %v (%dx%d)\nparams %s", t1.Sub(t), t2.Sub(t1), t3.Sub(t2), img.W, img.H, b)
}
