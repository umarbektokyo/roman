# Data notes

What we *know* about Roman data, with sources. "Unverified" means we have not seen it in a real file.

## Real Roman level-3 coadds on MAST (verified on real files, 2026-12-09)

Inspected `r01083_p_v03005001002001_083m06x44y57_f062_coadd.asdf` (Orion, program
1083, romancal 1.0.2) with `tools/asdfinfo`, then loaded a full 5-filter cell
(`083m06x57y60`, F062 F106 F146 F158 F213) end to end.

- **Access:** `GET https://mast.stsci.edu/search/roman/api/v0.1/retrieve_product?product_name=<obs_id>_coadd.asdf`
  answers **307** to a presigned S3 URL, **anonymously** (no token) for this public
  data. The S3 URL spells out `:443`; the signature covers the host *without* the
  port, so the request's Host header must drop it (Go keeps it and gets
  `SignatureDoesNotMatch`). Ranged reads work (206).
- **Size:** about 22 MB per filter file (lz4 makes the mostly empty cells small).
- **Tree:** `roman.meta.model_type = MosaicModel`, `product_type = p_visit_coadd`.
  Arrays, all `[5000, 5000]`, little-endian: `roman.data` float32 (the image),
  `roman.err`, `roman.weight`, `roman.var_poisson`, `roman.var_rnoise` float32,
  `roman.context` uint32 `[1,5000,5000]`.
- **Compression:** every block is **lz4**, in the asdf library's framing: chunks
  of [4-byte big-endian length][4-byte little-endian decoded size][lz4 block].
  `core/asdf/lz4.go` decodes it; sizes match the block headers.
- **Units:** no `meta.unit` key. Values: sky about 150–300 in a bright nebula
  field, 0.25 in a faint one (`meta.statistics.image_median`).
- **WCS** (`meta.wcsinfo`): `projection: TAN`, `ra_ref`/`dec_ref` (the projection
  region's tangent point), `x_ref`/`y_ref` (0-based reference pixel, far outside
  the cell, e.g. -31100.5, 31299.5), `pixel_scale_ref` (degrees, 1.5278e-5 =
  0.055″), `orientation_ref` 0, identity `rotation_matrix`. With
  CD = [[+s, 0], [0, +s]] the four corners match `s_region` to 1e-6°. So x grows
  with RA and row 0 is south: stored images are mirrored. The adapter turns them
  180° (north up, east left).
- **Coverage:** a visit coadd can cover a small part of its sky cell
  (`meta.statistics.good_pixel_fraction` 0.04 in one file); the rest is NaN. The
  adapter crops to where at least half the filters have data.
- **Saturated stars:** cores are NaN, with large *negative* artifacts beside them
  (down to -6e6). The adapter drops pixels below median - 20·σ, fills enclosed
  holes up to 2000 px with the brightest rim value, then fills what most filters
  cover from the edge inward.
- **Visits per cell-filter** (level-3 `_coadd` rows in the CAOM lists, counted
  2026-12-16): many have several. Program 1083: 2070 cell-filters with one
  visit, 1207 with 2 to 4. Program 1006: 1962 of 4198 with 9 or more.
  Program 1062: 846 of 996 with two. Exposures differ (294 s and 882 s are
  common in 1083); a few rows in 1084 have `t_exptime` 0. The adapter stacks
  the longest few (`ROMAN_MAX_VISITS`, default 4): the median gain over the
  longest single visit is 1.5× to 4× the exposure time, depending on the
  program.

## OpenUniverse 2024 simulated coadds (verified on the real files, 2026-12-06)

Official simulation (OpenUniverse et al. 2025, arXiv:2501.05632; doi:10.26131/IRSA569 for the preview). Public S3 bucket `nasa-irsa-simulations` (us-east-1), anonymous HTTPS works, Range requests work (`Accept-Ranges: bytes`, 206 replies).

- Path: `openuniverse2024/roman/preview/RomanWAS/images/coadds/<FILTER>/Row<row>/prod_<F>_<col>_<row>_map.fits`, where `<F>` is the first letter of the folder. Folders: Y106, J129, H158, F184, K213. Preview rows and columns are 12–23 (144 blocks); the full area has 36×36.
- Each file ≈ 490 MB. Primary HDU only matters to us: `BITPIX = -32`, `NAXIS = 4`, shape (NAXIS1..4) 2688, 2688, 15, 1. Header is one 2880-byte block. **Layer 0 is the simulated science image**, in e⁻/(0.11″)²/exposure. Layers 1–14 are noise realizations, injected stars/galaxies for shear tests, and white/1-f noise maps (source: the IRSA tutorial "Analyzing cloud-hosted simulated Roman coadded images", since removed from the site; read from the Caltech-IPAC/irsa-tutorials git history).
- WCS: `RA---STG`/`DEC--STG`, CRVAL (9.55, −44.1), CDELT ±1.0850694444444e−5 ° (0.039″/px, oversampled), LONPOLE 180, CRPIX 15424.5 for block (12,12): all blocks share one projection, CRPIX moves by 2560 px per block. So blocks are 2688 px on a 2560 px pitch (128 px overlap) and all filters share one grid.
- Our check: block (12,12)'s centre pixel through our STG code lands on IRSA's published centre (9.7633, −44.2526) within the test tolerance.
- Rows on disk run bottom-up (FITS); the adapter flips them so north is up and fixes the WCS (`fits.FlipY`).
- Real download: block (18,18), 5 filters, 138 MB, 43 s on a home line.

## Our synthetic files

`tools/synth` writes one file per detector per filter: `<dataset>_WFI0n_<filter>_cal.asdf`. The tree follows the known L2 layout (`roman.meta`, `roman.data` float32, `roman.dq` uint32 hot-pixel flags). We add our own `roman.meta.synthetic: true` and `roman.meta.approx_wcs` (TAN: crval, crpix, cd). **Those two keys are ours, not Roman's.** The ASDF adapter uses `approx_wcs` only if it's present.

## Verified compatibility

- Python `asdf` 6.0.0 opens our synthetic files (dtype, shape, meta OK).
- Our reader opens files written by Python `asdf` 6.0.0 with no compression, zlib and bzp2, including big-endian float64 (`core/asdf/testdata`).
