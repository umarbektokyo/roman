# roman

Turn Nancy Grace Roman Space Telescope data into a good-looking color photo, with no astronomy knowledge needed, and share it in a gallery. Live at **https://roman.umarbek.dev**.

Pick a patch of sky that Roman has observed, on a sky map. The app downloads it from NASA's archive (MAST), removes the sky glow, maps each infrared filter to a color, and develops it into an image that looks right before you touch anything. Shift-click up to 9 neighbouring patches to join them into one picture.

The site: `/` is a short intro for visitors and the newest pictures for people who are logged in. `/top` is the gallery, `/p/<id>` one picture, `/u/<handle>` a profile with a name and a bio, `/develop` the editor.

- **Guided** mode: a light pad (exposure up/down, contrast left/right), a spectrum ribbon where each filter is a draggable color node, moods, hue shift, chroma, highlights, shadows, noise, sharpen, star removal, sky level, warmth and vignette. A crop frame (1:1, 4:5, 3:2, 16:9, phone) fills itself with the picture and shows thirds lines. "surprise" picks a palette; hold `\` to compare with auto. Point at any control and a one-line caption says what it does.
- **Geek** mode shows the real pipeline as equations, in order. Click a line to switch that stage off. It also has histograms with draggable black/white points, the stretch curve, numeric inputs for every parameter, and raw/calibrated values with RA/Dec under the cursor.
- **Feed** (the home page): a picture-first wall of what people made, sorted by top, new or people you follow, filtered by target and searchable by title, author or place. Like or remix straight from the wall; open a picture (`/p/<id>`) for comments, its recipe, its remixes and more of the same target. Remix opens the exact recipe in the editor.
- **Export**: full resolution, 16-bit PNG, optionally on an information plate (night strip, paper print, or a spec sheet with the data and the math). The picture's pixels are never changed; the plate is added around them.

The data is **real Roman commissioning data** from MAST: Orion, the Large Magellanic Cloud, the Galactic bulge, M13 and three deep fields, all public with no proprietary period. Listing what exists needs nothing; downloading works anonymously (`MAST_TOKEN` is only needed for proprietary data). `DEMO=1` adds the synthetic and simulated (OpenUniverse 2024) datasets for trying the UI offline. Those are always labeled, in the UI, the gallery and every export.

## Quick start

```bash
make dev          # http://localhost:8080, real Roman data (needs MAST_TOKEN in .env to download)
make demo         # same, plus synthetic and simulated datasets
make test         # gofmt check, go vet, all tests
make build        # static binary in bin/roman
cp .env.example .env && chmod 600 .env   # optional: see Settings
docker compose up --build
```

Opening a Roman sky cell reads only the image arrays out of each filter's level-3 coadd (ranged HTTP reads) and caches them in `data/mast/cells/`. With `DEMO=1`, the first open of an OpenUniverse block downloads about 140 MB from NASA/IPAC IRSA's public S3 bucket (free, no account) and caches it in `data/openuniverse/`.

To try press images: put PNG/JPEG files in `data/images/`, optionally with a `<file>.json` sidecar (`title`, `date`, `description`, `credit`). To try real ASDF files: put them in `data/asdf/<dataset-name>/`, run `go run ./tools/asdfinfo <file>` first and read "Real data" below.

## Settings

| Flag | Env | Default | What |
|---|---|---|---|
| `-addr` | `ADDR` | `:8080` | listen address |
| `-data` | `DATA_DIR` | `data` | data root: `synth/`, `asdf/`, `images/`, `openuniverse/`, `social/` |
| `-healthcheck` | | | probe `/healthz` on `-addr` and exit 0/1 (for the scratch image) |
| | `MAST_TOKEN` | (none) | MAST API token for downloading Roman data. Free at https://auth.mast.stsci.edu/token. Without it, the sky map still lists everything, and opening a patch says what's missing. |
| | `DEMO` | (off) | `1` adds the synthetic and OpenUniverse demo datasets |
| | `ROMAN_MEMORY_GB` | 1 | memory for opened patches of sky, kept as float16 zoom levels: a 5-filter cell needs about 0.35 GB, an 8-filter one about 0.55 GB (twice that with the star control on). The process also gets a soft Go memory limit of this plus 1 GB (set `GOMEMLIMIT` to override) |
| | `ROMAN_MAX_VISITS` | 4 | visits stacked per filter (1–8). A sky cell is often observed several times; stacking the longest few gives a deeper, less noisy picture. The picture opens from the longest visit first and gets deeper by itself once the stack is ready. `1` turns stacking off |
| | `ROMAN_WHOLE` | off | whole-program mosaics to build in the background: `all` or dataset IDs (`roman-m13,roman-orion`). Built small programs first, the Galactic bulge last; the builder steps aside whenever someone downloads a cell. It downloads every cell once (about 1.3 TB for all seven at the server's 8 MB/s, two days or so) and keeps only a shrunk copy (a few GB in `data/mast/whole/`) |
| | `ROMAN_CACHE_GB` | 20 | disk for downloaded Roman data in `data/mast/cells/` (about 50 MB per filter, so roughly 80 five-filter cells). Past it, the least recently opened cells are deleted after each download |
| | `ROMAN_CONTACT` | (empty) | privacy contact (an email address), shown on /privacy. Required before opening sign-ups to the public |
| | `ROMAN_OPERATOR` | (empty) | who runs the site, shown on /privacy |
| | `ROMAN_HOSTING` | (empty) | where the server is, e.g. "Norway (EEA)", shown on /privacy |
| | `ROMAN_SESSION_KEY` | generated | HMAC key for login cookies, at least 32 characters. If unset, one is generated in `data/social/session.key`. |
| | `ROMAN_ADMIN` | (none) | handle of the admin account (may delete any post and reset passwords) |
| | `ROMAN_ADMIN_PASSWORD` | (none) | creates the admin account with this password on first start, if the handle is free |

Secrets go in `.env` (mode 600, git- and docker-ignored). `.env.example` lists the names with blank values.

## Accounts and login

- Sign up with a handle (3–20 of `a–z 0–9 _`) and a password (10+ characters). There is no email, so there is no self-service reset: the admin can reset a password and hand over the new one.
- Passwords are stored as PBKDF2-SHA256 with 600 000 iterations and a random salt.
- The session is an HMAC-signed cookie (`HttpOnly`, `Secure` behind HTTPS, `SameSite=Lax`). It renews on use and expires after 90 days unused. Changing your password signs out your other devices.
- Every request that changes something must carry `X-Requested-With: roman`, which other sites can't send.
- Limits: 5 wrong passwords per handle per 15 minutes (then a lockout), 30 login tries and 5 signups per IP per hour, 30 posts per day, and likes are rate-limited too. Behind Cloudflare the client IP comes from `CF-Connecting-IP`.
- Some handles are reserved (`nasa`, `stsci`, `admin`, …) so nobody can impersonate them.

## How it works

```
Source (openuniverse | synthetic | asdf | image) → Frame: N float32 channels + WCS
  → pipeline.Prepare (server, once): fill hot pixels, fit and remove sky plane, stats, histograms
  → pyramid of 512² tiles (all channels per tile); a starless pyramid too, built on first use
  → browser loads only visible tiles into WebGL2 texture arrays
  → shader: denoise · sharpen → star removal → black/white · exposure · sky level → filters→color → warmth
            → stretch → chroma → shadows → highlight roll-off → vignette
Export and gallery posts: the same recipe runs through core/pipeline.Render on the server at full resolution.
```

- **One pipeline, two implementations.** `web/gl.js` (GPU, live) and `core/pipeline/render.go` (Go, exports, posts and golden tests) do the same math. Measured parity: 0.73/255 mean difference with 8-bit tiles and denoise, sharpen, star removal, warmth and sky all on.
- **Auto defaults.** Black is set so the empty sky sits at the same low level in every filter, which makes it neutral. White is the 99.95th percentile. The asinh softening is solved so the sky lands at 9% brightness.
- **Color.** Roman sees infrared, so there is no "true color". Filters get hues by wavelength order (shortest blue, longest red), weighted so equal signal in every filter comes out white.
- **Star removal** is a grey morphological opening (erode then dilate, radius about 0.25″) applied only where a star stands out more than 5σ, so noise and nebulae stay. Very large or saturated star clusters only partly go away.
- **Sky map.** Every region knows its outline on the sky. The data picker shows them on a Hammer-Aitoff map of the whole sky (with the Milky Way and the ecliptic), then zooms into a dataset's blocks (scroll or pinch to zoom further, drag to move; filled blocks are already downloaded). Hovering a block shows the newest gallery picture made there. It opens from "Sky map" in the site header (`/explore`), from the title in the editor, or with `D`. These are the footprints of the data on this server, not Roman's survey plan.
- **Phones get 8-bit tiles** (`?q=8`, asinh-companded): ~0.45 MB instead of ~1.9 MB per tile, no visible difference.
- **Recipe links.** The URL fragment holds dataset, region and all params (`#d=…&g=…&p=<base64 JSON>`). Add `&view=1` to open it as a picture first. Exports carry the recipe in a PNG text chunk.
- **Credit.** Every frame carries its credit into the footer, the gallery and exports.

## How it talks to other sites

- **NASA/IPAC IRSA** (`nasa-irsa-simulations.s3.amazonaws.com`, public, free): the OpenUniverse 2024 coadds. The app reads the FITS header with an HTTP range request, then downloads only the science plane of each filter (about 29 MB of each 490 MB file). It identifies itself as `roman-photo/1` and downloads one block at a time.
- **MAST** (`mast.stsci.edu`): the list of Roman observations per program (anonymous, cached in `data/mast/`; after 6 h the old list is still served at once and refreshed in the background, since MAST takes up to a minute to answer), and the coadd files (anonymous for public data; MAST answers with a short-lived signed S3 link, read with range requests). All filters of a sky cell download at the same time, the visits of each filter one after another (up to 100 MB each, less where a visit covers little of the cell). Only the longest visit per filter is downloaded before the picture opens. The other visits are then downloaded and stacked in the background: weighted by exposure time, each visit's sky level matched to the stack block by block (128 px, interpolated; visits differ by gradients, not just a constant), artifacts beside saturated stars removed first. Where one side is at the local background and the other more than 5σ above it, the background side is kept, which removes satellite trails and cosmic rays that a single visit kept (seen in Orion; 0.01 to 0.1 % of pixels). Stars bright in both are averaged. Within 64 px of a visit's coverage edge (fewer exposures, ramps) the visit only fills gaps. A visit whose bright stars are shifted by more than 0.5 px, 10 % wider or narrower or 15 % brighter or fainter than the stack's, or that disagrees on more than 2 % of pixels, is left out: visits can be weeks apart (in M13 a later F087 visit had stars 20 % wider). Stacks made under an older rule still open and are rebuilt in the background. When the stack is ready, the server lets the single-visit frame go and open pages swap the deeper picture in, keeping their view and recipe. The stack is kept in `data/mast/cells/` (`<cell>_<filter>_stack.f16`) and the visit files are deleted; after that the cell opens in about 2 seconds for everyone. The picker marks those cells "ready".
- Nothing else. There's no analytics and no third-party script. The font (Inter, OFL) is served by the app.

## API

| | |
|---|---|
| `GET /api/datasets` | datasets, newest first |
| `GET /api/datasets/{id}/regions` | regions with footprint boxes, sky outlines, sizes and filters |
| `GET /api/load?dataset=&region=` | server-sent events: `progress` … `ready` (FrameInfo) or `fail` |
| `GET /api/tile/{key}/{z}/{x}/{y}` | float16 tile, gzip; `?q=8` for 8-bit asinh-coded; `?layer=s` for the starless layer |
| `GET /api/pixel/{key}?x=&y=` | raw and calibrated values per filter, RA/Dec |
| `POST /api/fullres/{key}` | body: recipe JSON → the plan for exporting the recipe's crop of a shrunk picture at full resolution in the browser: crop, full-resolution WCS and background planes, and the archive URL and size of each cell's files. 400 past 20000 px wide or 400 megapixels |
| `POST /api/export/{key}?bits=16\|8` | body: recipe JSON → PNG. `?plate=1`: body `{params, plate (PNG, base64), x, y, style}` mounts the image on the plate. `?max=N` shrinks (previews). |
| `GET /api/me` · `POST /api/signup\|login\|logout\|password\|profile` | account; `profile` sets `{name, bio}` |
| `GET /api/feed?sort=new\|top\|following&user=&target=&q=&offset=&limit=` | the feed, `{posts, next, targets}`; `target` is a dataset id or `sim`, `q` keeps posts whose title, author, target or place contain every word, `targets` counts the matching posts per target |
| `GET /api/sky/{dataset}` | newest post and post count per region |
| `GET /api/posts/{id}` · `POST /api/posts` · `DELETE /api/posts/{id}` · `POST /api/posts/{id}/restore\|like` | posts |
| `GET /img/{id}.jpg` · `/img/{id}.t.jpg` | post image (1600 px) and thumbnail (640 px) |

## Real data: status and plan

Checked 2026-12-06: MAST holds 647,239 public Roman observations from commissioning (Sep–Dec 2026), with no proprietary period. Seven programs with color (3+ filters) level-3 sky cells are offered. Details and sources are in [docs/DATA_NOTES.md](docs/DATA_NOTES.md).

- `openuniverse` adapter: **works** on the real files (FITS, STG projection). The data is a simulation and is labeled so.
- `image` adapter: **works**. Tested on our own PNG only.
- `asdf` adapter: **works on our synthetic files and on files written by the Python `asdf` library.** Not yet run on a real Roman file. Real `gwcs` WCS isn't evaluated. lz4 compression isn't supported.
- `mast` adapter: **works on real files.** Lists the real commissioning programs and their level-3 sky cells, and reads `_coadd.asdf` (lz4, `meta.wcsinfo`). See DATA_NOTES for what was verified.
- **Whole programs** (`ROMAN_WHOLE`): the server builds each program once, in the background, from every sky cell of its largest projection region (Orion: 570 cells, 14 gigapixels at full resolution). Each cell is downloaded (the longest visit per filter, or a stack already on disk), cleaned like any cell, shrunk K × K on a grid shared by the region (K so the whole fits about 40 megapixels: 9 for M13, 20 for Orion) and only the shrunk planes are kept. Filters are the most that 90 % of the cells all have (in M13 all 8 filters cover only 58 of 120 cells; a pixel missing a filter is a gap), and the few cells missing one are left out. The picker lists "Whole program" once a cell is built; an open whole picture fills in by itself every few minutes. Cells nearest the middle are built first.
- **Full resolution in the browser:** Export on a shrunk picture (a whole program, or two or more joined cells) offers the crop at full resolution. The server only sends a plan (`/api/fullres`); the page loads `web/wasm/fullres.wasm` (the server's own Go code, `core/fullres` via `cmd/romanwasm`, 3 MB gzipped), downloads each cell under the crop straight from MAST's public S3 bucket (it allows range reads from any page) over the person's own connection, cleans and prepares it as the server would, renders it with the recipe (vignette centred on the whole crop) and writes an 8-bit PNG in pieces, one row of cells at a time. Where cells overlap, each pixel comes from the cell whose centre is nearest. Denoise and star removal use the noise measured on the first cell for all of them. It uses each cell's longest visit, not the server's stacks. Up to 20000 px wide and 400 megapixels; a laptop handles it, a phone does not.
- **Joining cells:** shift-click up to 9 neighbouring cells (or "Select the 3 × 3 block around it"). Past about 40 megapixels each cell is binned as it arrives, on a grid shared by all of them, so only one full-size cell is in memory at a time.
- The picker hides cells more than 8° from the middle of their program (program 1083 has a stray group far from Orion). They still open by link.

## Data and backups

| Path | What | Back up? |
|---|---|---|
| `data/social/social.json` | accounts and posts (mode 600) | **yes** |
| `data/social/img/` | rendered post images | yes (they can't be re-rendered once the source frame changes) |
| `data/social/session.key` | generated cookie key, if `ROMAN_SESSION_KEY` is unset | yes, or logins reset |
| `data/mast/` | MAST program lists and downloaded planes (`cells/*.f16`) | no (downloaded again on demand) |
| `data/mast/whole/` | shrunk cells of whole-program mosaics (`<proposal>_k<K>/`) | no, but rebuilding downloads every cell again (days) |
| `data/openuniverse/` | download cache | no |
| `data/synth/` | generated demo data | no (`make synth`) |
| `data/images/`, `data/asdf/` | your own inputs | yours |

Downloaded planes are cached as `.f16`, our own format: `RF16`, a float32 power-of-two scale, then binary16 values (11 significant bits; on 58 real coadds the rounding adds under 0.5 % to the pixel noise, up to about 1.6 % on a stack). That is half of float32; older `.f32` cache files are converted the first time they are opened. Prepared frames live in memory only as their float16 zoom levels, the same numbers the tiles carry, up to `ROMAN_MEMORY_GB`, least recently used first. Exports and the star layer decode a temporary float32 copy and hand the memory back afterwards. When the server has let a frame go (memory, restart), its tiles answer 410 and the page quietly opens it again, keeping the view and the recipe.

## Files

| Path | What |
|---|---|
| `cmd/roman` | the binary: server + embedded UI |
| `core/asdf` · `core/fits` | ASDF reader/writer · FITS header and plane reader |
| `core/source` | `Source` interface, registry, adapters: `mast.go` (+ `mast_stack.go` visit stacking, `mast_whole.go` whole-program mosaics), `openuniverse.go`, `synthetic.go`, `asdfdir.go`, `image.go`; download cache `planecache.go` |
| `core/synth` | synthetic sky generator |
| `core/pipeline` | prepare, auto params, reference render, star removal, float16 zoom levels and tiles |
| `core/half` | float32 ↔ binary16 |
| `core/color` · `core/wcs` | filter wavelengths and hues · TAN/STG projections |
| `core/export` | PNG with text chunks (also streamed row by row), JPEG, mounting on a plate |
| `core/fullres` · `cmd/romanwasm` | full-resolution export of a shrunk picture, cell by cell · its WebAssembly build for the browser (`make wasm`, built into `web/wasm/`) |
| `server` | data API, tiles, exports |
| `social` | accounts, sessions, posts, likes, gallery pages |
| `web` | `index.html` + `app.js` (editor), `gl.js` (renderer + shader), `intro.js`, `plate.js` (export plates), `skymap.js`, `feed.html` + `feed.js` (gallery), `tokens.css`, icons and manifest |
| `tools/synth` · `tools/render` · `tools/asdfinfo` · `tools/icon` | demo data · CLI render (also reads cached MAST cells) · dump an ASDF tree · draw the icon PNGs |
| `tools/seed` | adds three example accounts with pictures from real data, over the public API (`-base URL`, `-only HANDLE`). Their bios say they are examples run by the site. Safe to run twice. |
| `docs/PLAN.md` · `docs/DATA_NOTES.md` | decisions · what we know about the data |

## Dependencies

- `go.yaml.in/yaml/v3`: ASDF trees are full YAML 1.1 with tags, and hand-parsing that is unreasonable.

Frontend: none. Plain ES modules, no build step.

## Credit

Data: NASA, STScI. Simulated data: OpenUniverse 2024 (OpenUniverse et al. 2025), NASA/IPAC IRSA, doi:10.26131/IRSA569.

## License

MIT. The data keeps its own terms: NASA data is public domain; OpenUniverse 2024 is credited above.

## Accounts and privacy

See `docs/PRODUCT.md` for the page map, the flows and the full table of what is stored and why.

- **Join:** handle and password, plus two unticked boxes (16 or older; terms and privacy notice). No email.
- **Recovery:** 8 one-time recovery codes, shown once at sign-up (stored as SHA-256). `/recover` resets the password with one. Settings can make new ones.
- **Your data:** Settings → Download my data gives one JSON file with everything (`GET /api/me/export`).
- **Delete:** Settings → Delete account (password and a second click). Everything is hidden at once and purged after 7 days by an hourly job; logging in before then cancels it.
- **Reports:** any logged-in person can report a post or comment; the admin's queue is `/admin`. Removing content shows the author the reason, and they can't restore it.
- **Cookies:** only the signed session cookie, so no consent banner is needed. IP addresses stay in memory for rate limits and are never written to disk.
