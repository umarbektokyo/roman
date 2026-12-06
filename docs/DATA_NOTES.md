# Data notes

What we *know* about Roman data, with sources. "Unverified" means we have no real file yet.

## Status on 2026-12-06

- No public Roman flight data on MAST. The only Roman data there is the 2022 DCL triplet test data: raw FITS for one detector (SCA 21816), in 1–58 GB tarballs. Not usable for pictures.
- First science images are shown on 2026-12-07 at AGU as press images (PNG/TIFF/JPEG). Those go through the `image` adapter.

## ASDF (from the Roman data handbook, "ASDF format information", updated 2026-11-18)

- Science tree lives under `tree["roman"]`. Keys seen: `roman.meta`, `roman.data`, and `dq` (via roman_datamodels).
- L2 cal `data` has shape (4088, 4088). **The dtype is not stated** (float32 expected).
- `meta.exposure.start_time` / `end_time`, plus `meta.observation.{obs_id, visit_id, program, ...}`.
- Block compression may be zlib, bzip2 or lz4. **Which one Roman uses is unverified.** Our reader handles zlib and bzip2 and reports lz4 as unsupported.
- WCS is a `gwcs` object. **We cannot evaluate it in Go.** Plan: approximate TAN from reference values, or `tools/convert.py` to fit TAN-SIP.
- Filter name: expected at `meta.instrument.optical_element`, **unverified**.
- Example name: `r0000101001001001001_01101_0001_WFI01_cal.asdf`.
- Simulated sample files (not yet downloaded): https://stsci.box.com/s/rgf1jmj5h72m31jd9citn8hmjialaih4
- Older roman_datamodels wrapped arrays in astropy `unit/quantity` tags. The reader unwraps `value` if it finds one.

## WFI filters (center wavelength, µm). Imaging only; prism and grism excluded.

F062 0.620 · F087 0.869 · F106 1.060 · F129 1.293 · F146 1.464 (wide) · F158 1.577 · F184 1.842 · F213 2.125
Source: Roman WFI optical elements table, from memory. **Verify against roman-docs before trusting the decimals.** Only the order matters for color mapping, and the order is certain.

## First real images (checked 2026-12-06 evening)

NASA reveals Roman's first images on 7 Dec 2026, 15:30 ET (21:30 Delft), at AGU26; they post on the Roman site and go to MAST with no proprietary period. Formal science operations start 1 Jan 2027. Nothing to inspect yet: the MAST adapter waits until a real file has been run through `tools/asdfinfo`.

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
