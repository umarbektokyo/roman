// @ts-check
// Avatars: the logo's 18 mirror segments (Roman's 18 detectors), with a
// pattern lit from the handle, so every person gets their own mark.

/** @type {[number, number][]} centre x, centre y (64-unit space), the real detector positions, as in icon.svg */
const SEG = [[11.84, 20.95], [11.79, 29.72], [11.73, 37.43], [19.89, 24.89], [19.87, 33.61], [19.86, 41.39], [27.98, 26.53], [27.95, 35.23], [27.94, 43.03], [36.07, 26.53], [36.05, 35.25], [36.03, 43.05], [44.16, 24.96], [44.14, 33.69], [44.12, 41.46], [52.23, 21.07], [52.23, 29.83], [52.27, 37.55]];

/** FNV-1a. @param {string} s */
function hash(s) {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 0x01000193) >>> 0; }
  return h;
}

/** An SVG avatar for a handle. @param {string} handle @param {number} [size] */
export function avatar(handle, size = 32) {
  let bits = hash(handle || '?');
  // keep between 7 and 13 segments lit, and mirror-ish balance from the hash
  let lit = SEG.map((_, k) => (bits >>> k) & 1);
  let n = lit.reduce((a, b) => a + b, 0);
  for (let k = 0; n < 7; k = (k + 5) % 18) if (!lit[k]) { lit[k] = 1; n++; }
  for (let k = 17; n > 13; k = (k + 13) % 18) if (lit[k]) { lit[k] = 0; n--; }
  const id = 'a' + (bits % 1e6);
  const rects = SEG.map(([x, y], k) =>
    `<rect x="${(x - 3.5).toFixed(2)}" y="${(y - 3.5).toFixed(2)}" width="7" height="7" rx="0.5" fill="${lit[k] ? `url(#${id})` : '#26262b'}"/>`).join('');
  return `<svg class="avatar" width="${size}" height="${size}" viewBox="0 0 64 64" aria-hidden="true"><defs><linearGradient id="${id}" gradientUnits="userSpaceOnUse" x1="10" y1="12" x2="54" y2="54"><stop offset="0" stop-color="#fbe7a1"/><stop offset=".45" stop-color="#e0ad4a"/><stop offset="1" stop-color="#8f5a1d"/></linearGradient></defs><rect width="64" height="64" rx="32" fill="#0d0d10"/>${rects}</svg>`;
}
