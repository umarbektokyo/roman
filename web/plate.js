// @ts-check
// Information plates for exports, drawn on a canvas around the picture.
// The picture itself is never drawn here at full size: the server mounts the
// untouched 16-bit pixels into the hole at (x, y). Previews draw a thumbnail.

/**
 * @typedef {{name:string, um:number, rgb:number[]}} PlateFilter
 * @typedef {{title:string, sub:string, synthetic:boolean, label:string, credit:string, date:string,
 *   ra:string, dec:string, fov:string, size:string, filters:PlateFilter[], recipe:[string,string][],
 *   eqs:string[], url:string}} PlateData
 * @typedef {{W:number, H:number, x:number, y:number}} PlateBox
 */

export const STYLES = [
  { id: 'none', name: 'image only', note: 'just the pixels, metadata inside the file' },
  { id: 'night', name: 'night strip', note: 'a dark caption under the picture' },
  { id: 'print', name: 'print', note: 'a paper border, the caption at the bottom' },
  { id: 'spec', name: 'spec sheet', note: 'a panel on the right with the data and the math' },
];

/** @param {string} style @param {number} w @param {number} h @returns {PlateBox} */
export function layout(style, w, h) {
  switch (style) {
    case 'night': {
      const ph = Math.max(150, Math.round(w * 0.15));
      return { W: w, H: h + ph, x: 0, y: 0 };
    }
    case 'print': {
      const m = Math.max(28, Math.round(Math.max(w, h) * 0.045));
      const b = Math.max(170, Math.round(w * 0.19));
      return { W: w + 2 * m, H: h + m + b, x: m, y: m };
    }
    case 'spec': {
      const pw = Math.max(380, Math.round(h * 0.46));
      return { W: w + pw, H: h, x: 0, y: 0 };
    }
    default: return { W: w, H: h, x: 0, y: 0 };
  }
}

const fam = () => getComputedStyle(document.body).fontFamily || 'system-ui, sans-serif';
/** @param {CanvasRenderingContext2D} g @param {number} px @param {number} [wt] */
const font = (g, px, wt = 400) => { g.font = `${wt} ${px}px ${fam()}`; };
/** @param {CanvasRenderingContext2D} g @param {string} s @param {number} max */
function clip(g, s, max) {
  if (g.measureText(s).width <= max) return s;
  while (s.length > 1 && g.measureText(s + '…').width > max) s = s.slice(0, -1);
  return s + '…';
}
/** @param {CanvasRenderingContext2D} g @param {string} s @param {number} x @param {number} y @param {number} max @param {number} [track] letter spacing in px */
function text(g, s, x, y, max = 1e9, track = 0) {
  g.letterSpacing = track + 'px';
  g.fillText(clip(g, s, max), x, y);
  g.letterSpacing = '0px';
}
/** Splits s into lines no wider than max. @param {CanvasRenderingContext2D} g @param {string} s @param {number} max */
function wrap(g, s, max) {
  const lines = [];
  let line = '';
  for (const wd of s.split(' ')) {
    if (line && g.measureText(line + ' ' + wd).width > max) { lines.push(line); line = wd; } else line = line ? line + ' ' + wd : wd;
  }
  return [...lines, line];
}
/** @param {number[]} rgb */
const css = (rgb) => `rgb(${rgb.map((v) => Math.round(v * 255)).join(',')})`;
const where = (/** @type {PlateData} */ d) => [d.ra && `α ${d.ra}`, d.dec && `δ ${d.dec}`].filter(Boolean).join('   ');

/**
 * Draws the plate for style into g (already sized W × H, or scaled to it).
 * @param {CanvasRenderingContext2D} g @param {string} style @param {PlateBox} box
 * @param {number} w @param {number} h @param {PlateData} d
 */
export function draw(g, style, box, w, h, d) {
  g.textBaseline = 'alphabetic';
  if (style === 'night') night(g, box, w, h, d);
  else if (style === 'print') print(g, box, w, h, d);
  else if (style === 'spec') spec(g, box, w, h, d);
  else { g.fillStyle = '#000'; g.fillRect(0, 0, box.W, box.H); }
}

/** @param {CanvasRenderingContext2D} g @param {PlateBox} box @param {number} w @param {number} h @param {PlateData} d */
function night(g, box, w, h, d) {
  const ph = box.H - h, u = ph / 150, pad = 26 * u, y0 = h;
  g.fillStyle = '#070708';
  g.fillRect(0, 0, box.W, box.H);
  g.fillStyle = 'rgba(255,255,255,0.10)';
  g.fillRect(0, y0, box.W, Math.max(1, u));
  const right = box.W - pad, colR = Math.min(box.W * 0.36, 420 * u);
  // left: what and where
  font(g, 10 * u, 500);
  g.fillStyle = d.synthetic ? '#e9c46a' : 'rgba(236,237,239,0.45)';
  text(g, (d.synthetic ? d.label : 'Nancy Grace Roman Space Telescope').toUpperCase(), pad, y0 + pad + 8 * u, box.W - colR - 2 * pad, 1.2 * u);
  font(g, 30 * u, 300);
  g.fillStyle = '#ecedef';
  text(g, d.title, pad, y0 + pad + 48 * u, box.W - colR - 2 * pad);
  font(g, 12.5 * u);
  g.fillStyle = 'rgba(236,237,239,0.58)';
  text(g, [d.sub, where(d), d.fov].filter(Boolean).join('   ·   '), pad, y0 + pad + 74 * u, box.W - colR - 2 * pad);
  font(g, 10 * u);
  g.fillStyle = 'rgba(236,237,239,0.32)';
  text(g, d.credit, pad, y0 + ph - pad + 2 * u, box.W - colR - 2 * pad);
  // right: the filters as colored dots, then the url
  font(g, 11.5 * u);
  g.textAlign = 'right';
  let x = right;
  const fy = y0 + pad + 8 * u;
  for (const f of [...d.filters].reverse()) {
    g.fillStyle = 'rgba(236,237,239,0.7)';
    g.fillText(f.name, x, fy);
    x -= g.measureText(f.name).width + 8 * u;
    g.fillStyle = css(f.rgb);
    g.beginPath(); g.arc(x, fy - 4 * u, 3.5 * u, 0, 7); g.fill();
    x -= 18 * u;
  }
  font(g, 10.5 * u);
  g.fillStyle = 'rgba(236,237,239,0.45)';
  const rows = d.recipe.slice(0, 2).map(([k, v]) => `${k} ${v}`);
  rows.forEach((r, i) => text(g, r, right, fy + (24 + 16 * i) * u, colR));
  g.fillStyle = 'rgba(236,237,239,0.32)';
  text(g, [d.date, d.url].filter(Boolean).join('   ·   '), right, y0 + ph - pad + 2 * u, colR);
  g.textAlign = 'left';
}

/** @param {CanvasRenderingContext2D} g @param {PlateBox} box @param {number} w @param {number} h @param {PlateData} d */
function print(g, box, w, h, d) {
  const m = box.x, b = box.H - h - m, u = b / 170, ink = '#1d1d1f';
  g.fillStyle = '#efede7';
  g.fillRect(0, 0, box.W, box.H);
  g.fillStyle = 'rgba(0,0,0,0.12)';
  g.fillRect(m - u, m - u, w + 2 * u, h + 2 * u); // a hairline edge, outside the picture
  const top = m + h, left = m, right = m + w, colR = Math.min(w * 0.4, 460 * u);
  font(g, 34 * u, 300);
  g.fillStyle = ink;
  text(g, d.title, left, top + 62 * u, w - colR - 24 * u);
  font(g, 13 * u);
  g.fillStyle = 'rgba(29,29,31,0.62)';
  text(g, [d.sub, d.date].filter(Boolean).join('   ·   '), left, top + 90 * u, w - colR - 24 * u);
  if (d.synthetic) {
    font(g, 10 * u, 500);
    g.fillStyle = '#9a5b16';
    text(g, d.label.toUpperCase(), left, top + 116 * u, w - colR - 24 * u, 1.2 * u);
  }
  font(g, 10 * u);
  g.fillStyle = 'rgba(29,29,31,0.42)';
  text(g, d.credit, left, top + b - 26 * u, w - 24 * u);
  // right: swatches (one square per filter, its color and name), coordinates
  g.textAlign = 'right';
  const sw = 22 * u, gap = 6 * u;
  let x = right - (sw + gap) * d.filters.length + gap;
  font(g, 9.5 * u, 500);
  for (const f of d.filters) {
    g.fillStyle = css(f.rgb.map((v) => 0.82 * v + 0.18 * 0.93)); // a little paper in the ink
    g.fillRect(x, top + 40 * u, sw, sw);
    g.fillStyle = 'rgba(29,29,31,0.55)';
    g.textAlign = 'center';
    g.fillText(f.name, x + sw / 2, top + 40 * u + sw + 13 * u);
    x += sw + gap;
  }
  g.textAlign = 'right';
  font(g, 12 * u);
  g.fillStyle = 'rgba(29,29,31,0.7)';
  text(g, where(d), right, top + 106 * u, colR);
  g.fillStyle = 'rgba(29,29,31,0.45)';
  text(g, [d.fov, d.url].filter(Boolean).join('   ·   '), right, top + 124 * u, colR);
  g.textAlign = 'left';
}

/** @param {CanvasRenderingContext2D} g @param {PlateBox} box @param {number} w @param {number} h @param {PlateData} d */
function spec(g, box, w, h, d) {
  const pw = box.W - w, u = pw / 380, x0 = w, pad = 30 * u, L = x0 + pad, R = box.W - pad, cw = R - L;
  g.fillStyle = '#0a0a0c';
  g.fillRect(0, 0, box.W, box.H);
  g.fillStyle = 'rgba(255,255,255,0.10)';
  g.fillRect(x0, 0, Math.max(1, u), box.H);
  let y = pad + 10 * u;
  const rule = () => { g.fillStyle = 'rgba(255,255,255,0.10)'; g.fillRect(L, y, cw, Math.max(1, u * 0.8)); y += 22 * u; };
  const label = (/** @type {string} */ s) => { font(g, 9.5 * u, 500); g.fillStyle = 'rgba(236,237,239,0.36)'; text(g, s, L, y, cw, 1.3 * u); y += 20 * u; };
  font(g, 9.5 * u, 500);
  g.fillStyle = d.synthetic ? '#e9c46a' : 'rgba(236,237,239,0.45)';
  g.letterSpacing = 1.3 * u + 'px';
  const kick = wrap(g, (d.synthetic ? d.label : 'Nancy Grace Roman Space Telescope').toUpperCase(), cw).slice(0, 2);
  g.letterSpacing = '0px';
  for (const ln of kick) { text(g, ln, L, y, cw, 1.3 * u); y += 15 * u; }
  y += 21 * u;
  font(g, 24 * u, 300);
  g.fillStyle = '#ecedef';
  for (const ln of wrap(g, d.title, cw).slice(0, 2)) { text(g, ln, L, y, cw); y += 30 * u; }
  font(g, 12 * u);
  g.fillStyle = 'rgba(236,237,239,0.58)';
  text(g, d.sub, L, y - 6 * u, cw);
  y += 20 * u;
  rule();
  // key facts
  /** @type {[string,string][]} */
  const kv = [['α', d.ra], ['δ', d.dec], ['field', d.fov], ['pixels', d.size], ['data', d.date]].filter(([, v]) => v);
  font(g, 12 * u);
  for (const [k, v] of kv) {
    g.fillStyle = 'rgba(236,237,239,0.40)'; text(g, k, L, y, 70 * u);
    g.fillStyle = '#ecedef'; text(g, v, L + 74 * u, y, cw - 74 * u);
    y += 19 * u;
  }
  y += 8 * u;
  rule();
  // the spectrum: where each filter sits in the infrared, and the color it was given
  label('FILTERS  ·  λ IN µm → COLOR');
  const a = 0.85, bnd = 2.35, sx = (/** @type {number} */ um) => L + ((um - a) / (bnd - a)) * cw;
  g.fillStyle = 'rgba(255,255,255,0.16)';
  g.fillRect(L, y + 14 * u, cw, Math.max(1, u * 0.8));
  font(g, 9 * u);
  g.textAlign = 'center';
  for (const t of [1, 1.5, 2]) { g.fillStyle = 'rgba(236,237,239,0.32)'; g.fillText(t.toFixed(1), sx(t), y + 32 * u); g.fillRect(sx(t), y + 11 * u, Math.max(1, u * 0.8), 6 * u); }
  for (const f of d.filters) {
    if (!f.um) continue;
    g.fillStyle = css(f.rgb);
    g.beginPath(); g.arc(sx(f.um), y + 14.5 * u, 4.5 * u, 0, 7); g.fill();
    g.fillStyle = 'rgba(236,237,239,0.7)';
    font(g, 9.5 * u, 500);
    g.fillText(f.name, sx(f.um), y);
  }
  g.textAlign = 'left';
  y += 56 * u;
  rule();
  // the math, in order
  label('PROCESS');
  font(g, 11.5 * u);
  const room = Math.floor((box.H - pad - 90 * u - y) / (18 * u));
  d.eqs.slice(0, Math.max(0, room)).forEach((e, i) => {
    g.fillStyle = 'rgba(236,237,239,0.30)'; g.fillText(String(i + 1), L, y);
    g.fillStyle = 'rgba(236,237,239,0.78)'; text(g, e, L + 20 * u, y, cw - 20 * u);
    y += 18 * u;
  });
  // foot
  y = box.H - pad - 34 * u;
  font(g, 10 * u);
  g.fillStyle = 'rgba(236,237,239,0.34)';
  const lines = wrap(g, d.credit, cw).slice(0, 3);
  y -= (lines.length - 1) * 14 * u;
  for (const ln of lines) { text(g, ln, L, y, cw); y += 14 * u; }
  g.fillStyle = 'rgba(236,237,239,0.5)';
  text(g, d.url, L, box.H - pad, cw);
}
