// Command seed fills an empty gallery with a few example accounts whose
// pictures are made from real Roman data. It talks to a running server over
// its public API (sign up, open a patch of sky, post a recipe), so it works the
// same against a local copy and the live site. Every account says in its bio
// that it is an example run by the site. Accounts that already exist are left
// alone, so running it twice is harmless.
//
//	go run ./tools/seed -base http://localhost:8080
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/pipeline"
)

const bioNote = "An example account run by this site, to show what Roman's data can look like."

type shot struct {
	dataset, region, title, mood string
	crop                         *[4]float64 // fraction of the frame: x, y, w, h
	tweak                        func(p *pipeline.Params)
}

type person struct {
	handle, name, about string
	shots               []shot
}

var orion9 = "083m06x56y59+083m06x57y59+083m06x58y59+083m06x56y60+083m06x57y60+083m06x58y60+083m06x56y61+083m06x57y61+083m06x58y61"

var people = []person{
	{"orion_darkroom", "Orion darkroom", "Mostly the Orion Nebula, one sky cell at a time.", []shot{
		{"roman-orion", orion9, "The heart of Orion, from nine sky cells", "natural", &[4]float64{0.335, 0.37, 0.56, 0.44}, func(p *pipeline.Params) { p.Highlights = 0.45; p.Shadows = 0.15 }},
		{"roman-orion", "083m06x57y60", "The Trapezium, up close", "ember", &[4]float64{0.18, 0.42, 0.56, 0.42}, func(p *pipeline.Params) { p.Highlights = 0.55; p.Vignette = 0.35 }},
		{"roman-orion", "083m06x58y61", "De Mairan's nebula (M43)", "vivid", nil, func(p *pipeline.Params) { p.Shadows = 0.25; p.Denoise = 0.4 }},
		{"roman-orion", "083m06x56y60", "The Orion Bar, in ice", "ice", &[4]float64{0.26, 0, 0.74, 0.7}, func(p *pipeline.Params) { p.Shadows = 0.3; p.Exposure = 0.3; p.Highlights = 0.5 }},
		{"roman-orion", "083m06x60y60", "OMC-2 in monochrome", "mono", nil, func(p *pipeline.Params) { p.Sharpen = 0.4; p.Sky = 0.2 }},
	}},
	{"cluster_notes", "Cluster notes", "Star clusters and crowded fields. I like them dense.", []shot{
		{"roman-m13", "249p38x29y63", "The core of M13, the Hercules cluster", "natural", &[4]float64{0, 0, 1, 0.86}, func(p *pipeline.Params) { p.Highlights = 0.6 }},
		{"roman-m13", "249p38x29y63", "Half a million suns, cooled down", "ice", &[4]float64{0.3, 0, 0.4, 0.4}, func(p *pipeline.Params) { p.Highlights = 0.7; p.Vignette = 0.4 }},
		{"roman-lmc", "082m68x30y42", "The bar of the Large Magellanic Cloud", "vivid", nil, func(p *pipeline.Params) { p.Highlights = 0.5; p.Saturation = 1.4 }},
		{"roman-lmc", "082m68x30y42", "Another galaxy's crowd, in grey", "mono", &[4]float64{0.25, 0.25, 0.5, 0.32}, func(p *pipeline.Params) { p.Sharpen = 0.5 }},
	}},
	{"deep_field_log", "Deep field log", "Faint galaxies in the deep fields. Most smudges here are whole galaxies.", []shot{
		{"roman-pfac", "", "Galaxies near the north ecliptic pole", "natural", nil, func(p *pipeline.Params) { p.Denoise = 0.5; p.Shadows = 0.2 }},
		{"roman-gap", "", "A southern field, warm", "ember", nil, func(p *pipeline.Params) { p.Denoise = 0.5; p.Sky = 0.25 }},
		{"roman-pfac", "", "Deep field, close up", "vivid", &[4]float64{0.35, 0.35, 0.3, 0.3}, func(p *pipeline.Params) { p.Denoise = 0.6; p.Sharpen = 0.3 }},
	}},
}

func main() {
	base := flag.String("base", "http://localhost:8080", "server to seed")
	pfac := flag.String("pfac", "", "region of roman-pfac to use")
	gap := flag.String("gap", "", "region of roman-gap to use")
	only := flag.String("only", "", "seed just this handle (for trying it out)")
	flag.Parse()
	for i := range people {
		for j := range people[i].shots {
			s := &people[i].shots[j]
			if s.region == "" && s.dataset == "roman-pfac" {
				s.region = *pfac
			}
			if s.region == "" && s.dataset == "roman-gap" {
				s.region = *gap
			}
		}
	}
	for _, pp := range people {
		if *only != "" && pp.handle != *only {
			continue
		}
		c := newClient(*base)
		pw := make([]byte, 24)
		rand.Read(pw)
		// the password is never shown or stored: nobody logs in to these; the admin can reset one if needed
		err := c.post("/api/signup", map[string]any{"handle": pp.handle, "password": base64.RawURLEncoding.EncodeToString(pw), "adult": true, "terms": true}, nil)
		if err != nil {
			log.Printf("%s: %v (skipped)", pp.handle, err)
			continue
		}
		if err := c.post("/api/profile", map[string]any{"name": pp.name, "bio": pp.about + " " + bioNote}, nil); err != nil {
			log.Fatalf("%s profile: %v", pp.handle, err)
		}
		for _, s := range pp.shots {
			if s.region == "" {
				log.Printf("%s: %q has no region (pass -pfac / -gap)", pp.handle, s.title)
				continue
			}
			t := time.Now()
			info, err := c.load(s.dataset, s.region)
			for try := 0; err != nil && strings.Contains(err.Error(), "stream") && try < 20; try++ {
				time.Sleep(2 * time.Second) // the proxy dropped the stream; the job goes on, rejoin it
				info, err = c.load(s.dataset, s.region)
			}
			if err != nil {
				log.Printf("%s: %q: %v", pp.handle, s.title, err)
				continue
			}
			p := info.Auto
			filters := make([]string, len(info.Channels))
			for i, ch := range info.Channels {
				filters[i] = ch.Filter
			}
			m := color.MoodByID(s.mood)
			for i, h := range color.Hues(filters, m) {
				p.Channels[i].Hue = h
			}
			p.Mood, p.Saturation = m.ID, m.Sat
			if s.tweak != nil {
				s.tweak(&p)
			}
			if s.crop != nil {
				p.Crop = &[4]float64{s.crop[0] * float64(info.W), s.crop[1] * float64(info.H), s.crop[2] * float64(info.W), s.crop[3] * float64(info.H)}
			}
			var out struct{ Post struct{ ID string } }
			if err := c.post("/api/posts", map[string]any{"key": info.Key, "params": p, "title": s.title}, &out); err != nil {
				log.Printf("%s: %q: %v", pp.handle, s.title, err)
				continue
			}
			log.Printf("%s: posted %q (%s) in %s", pp.handle, s.title, out.Post.ID, time.Since(t).Round(time.Second))
		}
	}
}

type client struct {
	base string
	hc   *http.Client
}

func newClient(base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{base: strings.TrimRight(base, "/"), hc: &http.Client{Jar: jar, Timeout: 40 * time.Minute}}
}

func (c *client) post(path string, body, out any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", c.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "roman")
	r, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	if r.StatusCode >= 300 {
		var e struct{ Error string }
		json.Unmarshal(raw, &e)
		return fmt.Errorf("%s: %d %s", path, r.StatusCode, e.Error)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

type frameInfo struct {
	Key      string
	W, H     int
	Channels []struct{ Filter string }
	Auto     pipeline.Params
}

// load opens a patch of sky and waits for the server's "ready" event.
func (c *client) load(ds, region string) (*frameInfo, error) {
	r, err := c.hc.Get(c.base + "/api/load?" + url.Values{"dataset": {ds}, "region": {region}}.Encode())
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	sc := bufio.NewScanner(r.Body)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == "ready":
			var fi frameInfo
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &fi); err != nil {
				return nil, err
			}
			return &fi, nil
		case strings.HasPrefix(line, "data: ") && event == "fail":
			return nil, fmt.Errorf("%s", strings.TrimPrefix(line, "data: "))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("the server closed the stream before the data was ready")
}
