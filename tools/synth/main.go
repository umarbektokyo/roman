// Command synth writes the synthetic demo datasets as ASDF files.
package main

import (
	"flag"
	"log"
	"path/filepath"
	"time"

	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/synth"
)

func main() {
	out := flag.String("out", "data/synth", "output root (one folder per dataset)")
	det := flag.Int("det", 0, "override detector size in pixels (real WFI: 4088)")
	flag.Parse()
	for _, p := range source.Presets() {
		c := p.Config
		if *det > 0 {
			c.DetW, c.DetH = *det, *det
		}
		t := time.Now()
		m := synth.Generate(c, nil)
		if err := synth.WriteASDF(filepath.Join(*out, p.ID), p.ID, c, m, p.Meta, p.Start); err != nil {
			log.Fatal(err)
		}
		w, h := c.Size()
		log.Printf("%s: %dx%d, %d filters, %d detectors in %v", p.ID, w, h, len(c.Filters), c.Cols*c.Rows, time.Since(t).Round(time.Millisecond))
	}
}
