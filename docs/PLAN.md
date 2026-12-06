# Plan — Roman astro photo app

Written 2026-12-06, the day before NASA shows Roman's first images (7 Dec 2026, AGU).

## What the web check found (2026-12-06)

| Fact | Source |
|---|---|
| Roman launched 30 Aug 2026 and is in commissioning. | MAST Roman page |
| MAST has **no public flight data yet**. The only Roman data there is 2022 ground "triplet test" data: raw FITS for one detector, in 1–58 GB tarballs. | MAST Roman page, triplet page |
| L2 products should reach MAST within ~48 h of the data needed to process them. L3/L4 come in versioned data releases. No date is set. | WFI processing doc, STScI newsletter 2026 |
| L2 cal file: `tree['roman']['data']`, shape (4088, 4088). Meta has `exposure.start_time` and `observation.*`. | Data handbook "ASDF format information" (updated 18 Nov 2026) |
| ASDF allows zlib, bzip2 and lz4 block compression. The handbook does **not** say which one Roman uses. | same |
| WCS is a `gwcs` object, a serialized Python transform graph. | same |
| Go ASDF libraries: `src-d/go-asdf` (no release in 5+ years), `astrogo/asdf` (WIP). | pkg.go.dev, GitHub |

So tomorrow brings press PNG/TIFF/JPEG files and nothing else for certain. Details go in `docs/DATA_NOTES.md`.

## Where I disagree with the brief

1. **No Go→WASM for now. The pipeline runs in Go on the server, and the stretch/color runs in a GPU shader.**
   The brief wants Go in a WASM worker *and* a GPU shader for live sliders. That puts the per-pixel math in two places (Go and GLSL), and the WASM half would do nothing the server can't. We need the server anyway, for the MAST proxy, CORS, caching and tiling. Go WASM is 2–3 MB gzipped before any of our code, adds a worker and a second build target, and copies the data a second time into the browser.
   Instead: non-local work (background subtraction, stats, pyramid, export) runs in Go on the server, and per-pixel live work runs in one fragment shader. `core/pipeline` is the reference implementation of that same per-pixel math. It drives the full-resolution export and the golden tests, and the shader is a port of it.
   For a desktop wrapper, **Wails runs Go natively**, so this split serves that better than WASM would. `core/` stays free of OS and network dependencies, so `GOOS=js` later is still a one-line build if we ever want an offline static site.
2. **No Vite, no npm, no TypeScript compile step.** The frontend is plain ES modules with JSDoc types and `// @ts-check`, embedded with `embed`, served as-is. You get one `go build`, no `node_modules`, and nothing to break. If you want type checking, `npx tsc --noEmit` can check the JSDoc later without being part of the build.
3. **ASDF in Go is fine for the file container. It is not fine for `gwcs`.** The container is easy: YAML tree, binary blocks, zlib and bzip2 from the stdlib. A `gwcs` transform graph is a serialized astropy model tree (polynomial distortion, affine maps, projection), and reimplementing it in Go is not reasonable. Plan: Go reads arrays and meta. For coordinates we use an approximate TAN WCS from `meta.wcsinfo`-style reference values if real files carry them. If we need exact WCS, `tools/convert.py` (asdf + gwcs) can fit a TAN-SIP header and write it next to the file. We'll decide once we see a real file. lz4 isn't in the stdlib. If Roman uses it, that's a small dependency or the Python converter.
4. **Scope.** M0–M5 plus the press-image adapter in one evening is tight but doable *because* of points 1 and 2. The cinematic intro (M8) and geek mode polish come after.
5. **Your global defaults vs this app.** The data is public and read-only, so there's no login page, no Preferences-for-secrets view and no ntfy. They'd add surface for nothing. The design follows the brief (minimal sci-fi), not the Blender look, as the brief explicitly overrides it. Docker, `-healthcheck` and a deploy to norway come once it's worth hosting.

## Architecture

```
cmd/roman      the single binary: server + embedded web UI (+ -healthcheck)
tools/synth    CLI: writes a synthetic Roman-like dataset as ASDF files
core/          pure Go, no net/os in hot paths, unit-tested
  asdf         minimal ASDF reader + writer (YAML tree + blocks, zlib/bzip2)
  source       Source interface; adapters: synthetic, asdf, image, openuniverse (FITS over HTTP ranges), (mast later)
  fits         minimal FITS reader: header, WCS (TAN/STG), one plane
  synth        deterministic generator: stars, PSF, Sersic galaxies, nebula, noise, hot pixels, mosaic gaps
  pipeline     background, stats, pyramid; per-pixel reference render (= shader math)
  color        filter wavelengths, filter→RGB by wavelength order, mood presets
  wcs          TAN projection: pixel↔RA/Dec, formatting
  export       16-bit PNG with credit/metadata text chunks
server/        HTTP API, fetch jobs with progress (SSE), tile cache on disk
web/           index.html, tokens.css, app.js, gl.js (WebGL2 tile renderer + shader)
```

Data flow: `Source.Fetch` → `Frame` (N float32 channels + WCS) → `pipeline.Prepare` (subtract background, compute stats and histograms, build a float16 pyramid of 512² tiles with all channels per tile) → disk cache → browser loads only the visible tiles into `TEXTURE_2D_ARRAY` R16F → shader does black/white, color mix, stretch, halo compression, denoise, saturation → screen. Export sends the same params to the server, which renders at full resolution in Go.

Shader stages, in order (mirrored in `core/pipeline.Render`). Every stage except normalize can be switched off in `Params.stg`; missing keys mean on.
1. Detail, from one 3×3 mean x̄ and a signal weight s = smoothstep(0.3, 1.5, snr): denoise `x += (x̄ − x)·σ·(1 − s)` (`dn`), sharpen `x += (x − x̄)·1.5η·s` (`sp`).
2. Star removal (`sr`): `x = x∘ + (1 − ρ)(x − x∘)`, where x∘ is the starless layer (grey opening, radius ≈ 0.25″, applied where the residual is over 5–10σ). The server builds it on first use and serves it as `?layer=s` tiles.
3. Sky plane added back, only if that stage (`bg`) is off.
4. Normalize per channel with sky level k = 0.03·sky: `((v − black_c)/(white_c − black_c)·2^exposure − k)/(1 − k)`.
5. Compose (`co`): `rgb = Σ_c weight_c · v_c` (filter→color by wavelength).
6. Warmth (`wm`): `r ·= 1 + 0.3τ`, `b ·= 1 − 0.3τ`.
7. Stretch (`st`): asinh (default), log, sqrt or linear. Either color-preserving (Lupton et al. 2004: stretch intensity, keep ratios) or per channel.
8. Saturation (`sa`) around Rec. 709 luminance.
9. Shadows (`sh`): `y += γ·0.9·y(1−y)²` per component (lifts or sinks faint light; black and white stay put).
10. Highlight roll-off (`hl`, soft knee on the max component), then scale down instead of clipping so bright stars keep their color.
11. Vignette (`vg`): `· (1 − ν·smoothstep(0.25, 1, r))`, with r measured in the crop frame, not the whole image.

The crop (`Params.crop`, image px) only changes what Go renders and where the vignette sits; the GPU always draws the whole visible view.

Gaps are not NaN in tiles but a sentinel (−65504), because fast-math shader compilers may drop `isnan()`.

## Milestones and status (2026-12-06 evening)

| | Status |
|---|---|
| M0 skeleton | done |
| M1 synth + Source + ASDF | done. ASDF reader checked against the Python `asdf` 6.0 library in both directions. |
| M2 pipeline + goldens | done |
| M3 WebGL2 viewer | done. Pan/zoom/pinch/keys. GPU 1.2 ms/frame at 1456×1412 device px (Chromium, Apple GPU). GPU↔Go parity: mean 0.007/255. |
| M4 color + auto + guided | done |
| M5 picker + progress + cache | done. SSE progress, detector footprint map, in-memory cache of the last 3 regions. No disk tile cache yet. |
| M6 geek mode | mostly done: histograms with draggable black/white, stretch curve, stage toggles, pixel readout with RA/Dec. |
| M7 export + recipe | done: 8/16-bit PNG with credit, disclaimer, recipe and WCS text chunks; recipe in URL fragment. No TIFF. |
| M8 intro + polish | done: a first-open intro (~15 s, skippable, never with reduced motion) develops the real frame: raw linear → asinh with live β → filters arrive one by one in color → hand-off. Replay from the keys sheet. UI redesigned: full-bleed image, floating hairline panel, math notation, light pad, spectrum ribbon, frame/crop, surprise palette, hold-to-compare, shadows, vignette. |
| M9 real data | image adapter done (tested only on our own PNG). ASDF adapter untested on real Roman files. FITS reader + OpenUniverse 2024 adapter done and run on the real bucket (simulated data, labeled). MAST adapter after the first public files exist (7 Dec 2026). |
| M10 gallery | done: handle + password accounts, posts rendered on the server from the recipe, likes, remixes, a picture-first view for shared links, export plates (pixels untouched, plate mounted around them), sky map with per-region previews, star removal, sharpen, warmth, sky level, logo. Deployed to roman.umarbek.dev. |

## Open questions and risks

- Which compression and which tags real Roman files use. → Inspect the first real file and record it in DATA_NOTES.
- Where the filter name lives (we expect `meta.instrument.optical_element`, **unverified**).
- Press images are already stretched 8/16-bit RGB. Re-stretching them looks bad, so the image adapter marks frames `Prestretched`, and defaults become identity.
- Mobile GPU: R16F textures are filterable in WebGL2 core, so no extension is needed. Many tiles × 8 channels can exhaust memory, so the tile cache is LRU and capped.
- The real WFI is 18 × 4088². A full mosaic at 4 filters is ~2.4 GB of float32, so the server must prepare tiles in a streaming way per detector. Synthetic uses a 3×2 layout of 1024² detectors so it runs everywhere.

- Tiles are float16 at ~1.88 MB each gzipped (gzip barely helps on noise). Phones, save-data and 2g/3g links get 8-bit asinh-companded tiles instead (`?q=8`; code 0 = gap, step ≈0.3σ at the sky): 0.41–0.51 MB per full tile, 3.7–4.6× smaller. Force either with `?q=8` / `?q=16` on the page URL. GPU↔Go parity with q8 tiles, shadows, vignette and crop: mean 0.62/255, max 7/255.
- Phones: layout checked at 375 px in Chromium (no horizontal overflow). **Not checked in WebKit/iOS Safari** (needs a full Xcode install for the simulator). Pinch is implemented with pointer events but untested on a real touch screen.
- L2 files from different filters are different exposures with different pointings. Real multi-filter color from L2 needs resampling onto a common grid. Our mosaic placement only shifts (no rotation or distortion). L3 coadds are the realistic path to color.
