# roman

Turn Nancy Grace Roman Space Telescope data into a good-looking color photo, with no astronomy knowledge needed. Pick a date, a dataset and a region; the app fetches it, removes the sky glow, maps each infrared filter to a color, and develops it into an image that looks right before you touch anything. **Guided** mode has five plain-language controls. **Geek** mode shows the real pipeline: histograms, black/white points, stretch function, filter→color mapping, stage toggles, and per-pixel raw/calibrated values with RA/Dec.

Until real Roman science data reaches MAST, the app runs on **synthetic** Roman-like data (always labeled as such) and on **press images** you drop into a folder.

## Quick start

```bash
make dev          # http://localhost:8080, generates the synthetic demo data on first load (~3 s)
make test         # gofmt check, go vet, all tests
make build        # static binary in bin/roman
docker compose up --build
```

To try press images: put PNG/JPEG files in `data/images/`, optionally with a `<file>.json` sidecar (`title`, `date`, `description`, `credit`). TIFF isn't decoded yet. On macOS: `sips -s format png in.tif --out data/images/out.png`.

To try real ASDF files: put them in `data/asdf/<dataset-name>/`, then run `go run ./tools/asdfinfo <file>` first and read the "Real data" section below.

## Settings

| Flag | Env | Default | What |
|---|---|---|---|
| `-addr` | `ADDR` | `:8080` | listen address |
| `-data` | `DATA_DIR` | `data` | data root: `synth/`, `asdf/`, `images/` |
| `-healthcheck` | | | probe `/healthz` on `-addr` and exit 0/1 (for the scratch image) |

There are no secrets and no login: all data is public and read-only.

## How it works

```
Source (synthetic | asdf | image) → Frame: N float32 channels + WCS
  → pipeline.Prepare (server, once): fill hot pixels, fit and remove sky plane, stats, histograms
  → pyramid of 512² float16 tiles (all channels per tile)
  → browser loads only visible tiles into WebGL2 texture arrays
  → fragment shader: denoise → black/white → filters→color → stretch → saturation → highlight roll-off
Export: the same params go to the server, which runs core/pipeline.Render at full resolution → 16-bit PNG.
```

- **One pipeline, two implementations.** `web/gl.js` (GPU, live) and `core/pipeline/render.go` (Go, export and golden tests) do the same math. Measured parity on the synthetic nebula: mean difference 0.007/255, max 5/255 in 0.005% of values (float16 tiles).
- **Auto defaults.** Black is set so the empty sky sits at the same low level in every filter, which makes the sky neutral. White is the 99.95th percentile. asinh softening is solved so the sky lands at 9% brightness.
- **Color.** Roman sees infrared, so there is no "true color". Filters get hues by wavelength order (shortest blue, longest red), weighted so equal signal in every filter comes out white. Moods change the hue range.
- **Recipe links.** The URL fragment holds dataset, region and all params (`#d=…&g=…&p=<base64 JSON>`). Opening it reproduces the image. Exports carry the same recipe in a PNG text chunk.
- **Credit.** Every frame carries its credit into the footer and the export metadata. Synthetic data is labeled in the UI and in exports (`Disclaimer` chunk).

## API

| | |
|---|---|
| `GET /api/datasets` | datasets, newest first |
| `GET /api/datasets/{id}/regions` | regions with footprint boxes, sizes, filters |
| `GET /api/load?dataset=&region=` | server-sent events: `progress` … `ready` (FrameInfo) or `fail` |
| `GET /api/tile/{key}/{z}/{x}/{y}` | float16 tile, channel-major, gzip |
| `GET /api/pixel/{key}?x=&y=` | raw and calibrated values per filter, RA/Dec |
| `POST /api/export/{key}?bits=16\|8` | body: params JSON → PNG |

## Real data: status and plan

Checked 2026-12-06: Roman launched 30 Aug 2026, but MAST has no public flight science data yet. Details and sources are in [docs/DATA_NOTES.md](docs/DATA_NOTES.md).

- `image` adapter: **works**. Tested on our own PNG only, not yet on a NASA press image.
- `asdf` adapter: **works on our synthetic files and on files written by the Python `asdf` library** (raw, zlib, bzip2, big-endian, astropy quantities). **Not yet run on a real Roman file.** Real `gwcs` WCS is not evaluated (see PLAN.md). lz4 compression is not supported.
- `mast` adapter: not written. It will cache downloads under `data/`, identify itself in the User-Agent and rate-limit.

## Data and backups

`data/` is a cache: `synth/` can be regenerated (`make synth`), and `images/` and `asdf/` hold your own inputs. Nothing else is stored. Prepared frames live in memory (last 3).

## Files

| Path | What |
|---|---|
| `cmd/roman` | the binary: server + embedded UI |
| `core/asdf` | ASDF reader/writer |
| `core/source` | `Source` interface, registry, adapters: `synthetic.go`, `asdfdir.go`, `image.go` |
| `core/synth` | synthetic sky generator and ASDF writer |
| `core/pipeline` | prepare, auto params, reference render, tiles, float16 |
| `core/color` | filter wavelengths, moods, hue weights |
| `core/wcs` | TAN projection, RA/Dec formatting |
| `core/export` | PNG with text chunks |
| `server` | HTTP API |
| `web` | `index.html`, `app.js` (UI glue), `gl.js` (renderer + shader), `tokens.css`, `app.css` |
| `tools/synth` · `tools/render` · `tools/asdfinfo` | write demo data · render to PNG from the CLI · dump an ASDF tree |
| `docs/PLAN.md` · `docs/DATA_NOTES.md` | decisions, risks · what we know about the data |

## Dependencies

- `go.yaml.in/yaml/v3`: ASDF trees are full YAML 1.1 with tags, and hand-parsing that is unreasonable.

Frontend: none. Plain ES modules, no build step.
