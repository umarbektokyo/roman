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

## Our synthetic files

`tools/synth` writes one file per detector per filter: `<dataset>_WFI0n_<filter>_cal.asdf`. The tree follows the known L2 layout (`roman.meta`, `roman.data` float32, `roman.dq` uint32 hot-pixel flags). We add our own `roman.meta.synthetic: true` and `roman.meta.approx_wcs` (TAN: crval, crpix, cd). **Those two keys are ours, not Roman's.** The ASDF adapter uses `approx_wcs` only if it's present.

## Verified compatibility

- Python `asdf` 6.0.0 opens our synthetic files (dtype, shape, meta OK).
- Our reader opens files written by Python `asdf` 6.0.0 with no compression, zlib and bzp2, including big-endian float64 (`core/asdf/testdata`).
