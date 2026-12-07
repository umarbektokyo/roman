// @ts-check
// The export plate: a narrow gold strip on the right edge of the picture that
// carries the whole recipe as a bitmap code, signed with the author's name in
// pixel letters woven into the code, next to a gold scale and a faint color
// trace. The picture's own pixels are never drawn here at full size: the server
// mounts the untouched 16-bit image at (0, 0). See docs/PLATE.md for the format.

/**
 * @typedef {{code:Uint8Array, name:string, hues:number[], trace:number[][], arcminPx:number}} PlateData
 * @typedef {{W:number, H:number, x:number, y:number, cell:number, cols:number}} PlateBox
 */

export const STYLES = [
  { id: 'none', name: 'Image only', note: 'just the pixels; the recipe is inside the PNG file' },
  { id: 'edge', name: 'Gold edge', note: 'a strip on the right that carries the recipe as a code, signed with your name' },
];

export const GOLD = '#e3b45a';
const OFF = '#0d0d0f', INK = '#060607';
const MIN_COLS = 16, MAX_COLS = 48, TAIL = 13; // TAIL: cells right of the lane (gap, scale, trace)

/** Cell size in px for an image this tall: at least 3 px, about 540 rows. @param {number} h */
export const cellFor = (h) => Math.max(3, Math.round(h / 540));
const padFor = (/** @type {number} */ cell) => 4 * cell;
/** Lane rows for a plate of height h. @param {number} h @param {number} cell */
function rowsFor(h, cell) { const pad = padFor(cell), rows = Math.floor((h - 2 * pad) / cell); return { rows, y0: pad + Math.floor((h - 2 * pad - rows * cell) / 2) }; }

// ---- payload: "RM1", u16 length, deflate-raw(JSON), crc32 ------------------------------------
const MAGIC = [0x52, 0x4d, 0x31];
const crcT = Array.from({ length: 256 }, (_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c >>> 0; });
/** @param {Uint8Array} b */
const crc32 = (b) => { let c = 0xffffffff; for (const x of b) c = crcT[(c ^ x) & 255] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
/** @param {Uint8Array} b @param {any} s */
const pipe = async (b, s) => new Uint8Array(await new Response(new Blob([b]).stream().pipeThrough(s)).arrayBuffer());

/** @param {any} obj @returns {Promise<Uint8Array>} */
export async function pack(obj) {
  const z = await pipe(new TextEncoder().encode(JSON.stringify(obj)), new CompressionStream('deflate-raw'));
  const out = new Uint8Array(9 + z.length), dv = new DataView(out.buffer);
  out.set(MAGIC); dv.setUint16(3, z.length); out.set(z, 5); dv.setUint32(5 + z.length, crc32(z));
  return out;
}
/** @param {Uint8Array} b */
async function unpack(b) {
  if (b.length < 9 || MAGIC.some((m, i) => b[i] !== m)) return null;
  const dv = new DataView(b.buffer, b.byteOffset), n = dv.getUint16(3);
  if (5 + n + 4 > b.length) return null;
  const z = b.slice(5, 5 + n);
  if (crc32(z) !== dv.getUint32(5 + n)) return null;
  return JSON.parse(new TextDecoder().decode(await pipe(z, new DecompressionStream('deflate-raw'))));
}

// ---- 3x5 pixel font ---------------------------------------------------------------------------
/** @type {Record<string,string>} */
const FONT = {
  A: '.#.#.#####.##.#', B: '##.#.###.#.###.', C: '.###..#..#...##', D: '##.#.##.##.###.', E: '####..##.#..###', F: '####..##.#..#..',
  G: '.###..#.##.#.##', H: '#.##.#####.##.#', I: '###.#..#..#.###', J: '..#..#..##.#.#.', K: '#.##.###.#.##.#', L: '#..#..#..#..###',
  M: '#.########.##.#', N: '##.#.##.##.##.#', O: '.#.#.##.##.#.#.', P: '##.#.###.#..#..', Q: '.#.#.##.###..##', R: '##.#.###.#.##.#',
  S: '.###...#...###.', T: '###.#..#..#..#.', U: '#.##.##.##.####', V: '#.##.##.##.#.#.', W: '#.##.########.#', X: '#.##.#.#.#.##.#',
  Y: '#.##.#.#..#..#.', Z: '###..#.#.#..###', 0: '####.##.##.####', 1: '.#.##..#..#.###', 2: '##...#.#.#..###', 3: '##...#.#...###.',
  4: '#.##.####..#..#', 5: '####..##...###.', 6: '.###..####.####', 7: '###..#.#..#..#.', 8: '####.#####.####', 9: '####.####..###.',
  _: '............###', '-': '......###......', ' ': '...............',
};
/** Lit cells of a name read bottom to top: [along, across]. @param {string} s */
function letters(s) {
  /** @type {[number, number][]} */ const out = [];
  [...s.toUpperCase()].forEach((ch, n) => {
    const g = (FONT[ch] || FONT[' ']).padEnd(15, '.');
    for (let gy = 0; gy < 5; gy++) for (let gx = 0; gx < 3; gx++) if (g[gy * 3 + gx] === '#') out.push([n * 4 + gx, gy]);
  });
  return { cells: out, length: s.length * 4 - 1 };
}

// ---- layout and drawing -----------------------------------------------------------------------
/** The least columns that hold the code. @param {number} h @param {number} cell @param {number} nbytes @param {string} name */
function colsFor(h, cell, nbytes, name) {
  const { rows } = rowsFor(h, cell), band = name ? letters(name).length + 6 : 0;
  for (let cols = MIN_COLS; cols <= MAX_COLS; cols += 2) if ((rows - band) * (cols - 2) >= nbytes * 8) return cols;
  return 0;
}

/** @param {string} style @param {number} w @param {number} h @param {PlateData} [d] @returns {PlateBox} */
export function layout(style, w, h, d) {
  if (style !== 'edge') return { W: w, H: h, x: 0, y: 0, cell: 0, cols: 0 };
  const cell = cellFor(h), cols = d ? colsFor(h, cell, d.code.length, d.name) || MAX_COLS : MIN_COLS;
  return { W: w + (2 + cols + TAIL) * cell, H: h, x: 0, y: 0, cell, cols };
}

/** Rows of the name: both clock columns alike there, so readers skip them. */
function bandRows(/** @type {number} */ rows, /** @type {string} */ name) {
  if (!name) return { start: rows, len: 0 };
  const len = letters(name).length + 6;
  return { start: rows - len, len };
}

/**
 * Draws the plate (not the picture) into g. The caller leaves the picture's area for the server.
 * @param {CanvasRenderingContext2D|OffscreenCanvasRenderingContext2D} g @param {string} style @param {PlateBox} L
 * @param {number} w @param {number} h @param {PlateData} d
 */
export function draw(g, style, L, w, h, d) {
  if (style !== 'edge') return;
  const { cell, cols } = L, x = w + 2 * cell, { rows, y0 } = rowsFor(h, cell);
  g.fillStyle = INK; g.fillRect(w, 0, L.W - w, h);
  const band = bandRows(rows, d.name);
  // the name: letter cells, a gold outline, then a dark ring, in passes so inner rings win
  /** @type {Map<number,string>} */ const mark = new Map();
  if (d.name) {
    const { cells, length } = letters(d.name), c0 = Math.floor((cols - 5) / 2), rEnd = band.start + band.len - 1 - Math.floor((band.len - length) / 2);
    const ink = cells.map(([a, b]) => [rEnd - a, c0 + b]);
    for (const [r, c] of ink) mark.set(r * cols + c, 'ink');
    ['halo', 'ring'].forEach((kind, i) => {
      const add = [];
      for (const [r, c] of ink) for (let dr = -(i + 1); dr <= i + 1; dr++) for (let dc = -(i + 1); dc <= i + 1; dc++) {
        const cc = c + dc, k = (r + dr) * cols + cc;
        if (cc > 0 && cc < cols - 1 && !mark.has(k)) add.push(k);
      }
      for (const k of add) if (!mark.has(k)) mark.set(k, kind);
    });
  }
  const bits = []; for (const b of d.code) for (let k = 7; k >= 0; k--) bits.push((b >> k) & 1);
  let st = 0x9e3779b9; const noise = () => { st ^= st << 13; st ^= st >>> 17; st ^= st << 5; return (st >>> 7) & 1; };
  let bi = 0, dr = 0;
  for (let r = 0; r < rows; r++) {
    const y = y0 + r * cell, text = r >= band.start && r < band.start + band.len, ph = text ? r & 1 : dr++ & 1;
    for (let c = 0; c < cols; c++) {
      const m = mark.get(r * cols + c);
      let on = c === 0 ? ph : c === cols - 1 ? (text ? ph : 1 - ph) : text ? noise() : bi < bits.length ? bits[bi++] : noise();
      if (m) on = m === 'halo' ? 1 : 0;
      g.fillStyle = on ? GOLD : OFF; g.fillRect(x + c * cell, y, cell, cell);
    }
  }
  // gold scale: a tick every half arcminute of sky (if known), and the color trace beside it
  const rx = x + (cols + 4) * cell, pad = padFor(cell);
  d.trace.forEach((row, s) => row.forEach((v, i) => {
    if (v < 0.08) return;
    g.fillStyle = `hsl(${d.hues[i] < 0 ? 0 : d.hues[i]} ${d.hues[i] < 0 ? 0 : 72}% ${10 + v * 48}%)`;
    g.fillRect(rx + cell + i * Math.max(2, Math.round(cell * 0.7)), s * h / d.trace.length, Math.max(1, cell / 3), Math.ceil(h / d.trace.length));
  }));
  g.fillStyle = GOLD; g.fillRect(rx, pad, Math.max(1.5, cell / 2), h - 2 * pad);
  if (d.arcminPx > 0) for (let k = 0; h - pad - k * d.arcminPx / 2 >= pad; k++) { const len = (k & 1 ? 1.5 : 3) * cell; g.fillRect(rx - len, h - pad - k * d.arcminPx / 2, len, Math.max(1.5, cell / 2)); }
}

/**
 * Finds and reads the code in a picture with a gold edge. Returns the stored object, or null.
 * @param {ImageData} im
 */
export async function read(im) {
  const { width: W, height: H, data: px } = im, cell = cellFor(H), { rows, y0 } = rowsFor(H, cell);
  const on = (/** @type {number} */ x, /** @type {number} */ c, /** @type {number} */ r) => {
    const X = Math.round(x + c * cell + cell / 2 - 0.5), Y = Math.round(y0 + r * cell + cell / 2 - 0.5), k = (Y * W + X) * 4;
    return px[k] + px[k + 1] + px[k + 2] > 210 ? 1 : 0;
  };
  for (let cols = MIN_COLS; cols <= MAX_COLS; cols += 2) {
    const x = W - (cols + TAIL) * cell;
    if (x < 0) break;
    const bits = [];
    for (let r = 0; r < rows; r++) {
      if (on(x, 0, r) === on(x, cols - 1, r)) continue;
      for (let c = 1; c < cols - 1; c++) bits.push(on(x, c, r));
    }
    const b = new Uint8Array(bits.length >> 3);
    for (let i = 0; i < b.length; i++) for (let k = 0; k < 8; k++) b[i] = (b[i] << 1) | bits[i * 8 + k];
    const got = await unpack(b).catch(() => null);
    if (got) return got;
  }
  return null;
}

/**
 * How much of each filter's color is in each horizontal slice of the picture (for the trace).
 * @param {ImageData} im @param {number[]} hues @param {(h:number)=>number[]} hueRGB @param {number} [n]
 */
export function trace(im, hues, hueRGB, n = 160) {
  const { width: w, height: h, data: px } = im, dirs = hues.map((hh) => hueRGB(hh)), out = [];
  for (let s = 0; s < n; s++) {
    const y0 = Math.floor(s * h / n), y1 = Math.max(y0 + 1, Math.floor((s + 1) * h / n)), acc = [0, 0, 0];
    for (let y = y0; y < y1; y++) for (let x = 0; x < w; x++) { const k = (y * w + x) * 4; acc[0] += px[k]; acc[1] += px[k + 1]; acc[2] += px[k + 2]; }
    const m = acc.map((v) => v / ((y1 - y0) * w * 255));
    out.push(dirs.map((d) => (m[0] * d[0] + m[1] * d[1] + m[2] * d[2]) / ((d[0] + d[1] + d[2]) || 1)));
  }
  const f = out.flat(), mx = Math.max(...f), mn = Math.min(...f);
  return out.map((r) => r.map((v) => (v - mn) / (mx - mn || 1)));
}
