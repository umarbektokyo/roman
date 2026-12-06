// Command asdfinfo prints the tree of an ASDF file: every ndarray with dtype
// and shape, scalar leaves, and block compression. Run it first on any new
// real Roman file, and record what you learn in docs/DATA_NOTES.md.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/umarbektokyo/roman/core/asdf"
)

func main() {
	depth := flag.Int("depth", 6, "max mapping depth")
	flag.Parse()
	for _, p := range flag.Args() {
		raw, err := os.ReadFile(p)
		if err != nil {
			log.Fatal(err)
		}
		f, err := asdf.Parse(raw)
		if err != nil {
			log.Fatalf("%s: %v", p, err)
		}
		fmt.Println("==", p)
		for _, l := range f.Describe(*depth) {
			fmt.Println(l)
		}
	}
}
