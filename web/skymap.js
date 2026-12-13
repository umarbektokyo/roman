// @ts-check
// The sky map in the data picker. Two views:
//   whole sky: Hammer-Aitoff, RA 0 in the middle and east to the left, a
//     30° grid, the Milky Way (b = 0) and the ecliptic. Each dataset is a mark.
//   one dataset: a flat local view (north up, east left) with every region's
//     outline. Hovering a region shows the newest gallery picture made there.
//     Wheel or pinch zooms, drag moves, so hundreds of small cells stay usable.
// It shows the footprints of the data this server has, not Roman's survey plan.

const D2R = Math.PI / 180;
const NS = 'http://www.w3.org/2000/svg';

/** @param {number} a */
const wrap180 = (a) => ((((a + 180) % 360) + 360) % 360) - 180;

/** Hammer-Aitoff, scaled to a 2:1 box of width 2·W2. @param {number} ra @param {number} dec */
function hammer(ra, dec) {
  const l = -wrap180(ra) * D2R, p = dec * D2R;
  const z = Math.sqrt(1 + Math.cos(p) * Math.cos(l / 2));
  return [(2 * Math.SQRT2 * Math.cos(p) * Math.sin(l / 2)) / z, (-Math.SQRT2 * Math.sin(p)) / z];
}

/** Galactic (l, b) → equatorial (RA, Dec), J2000. @param {number} l @param {number} b */
function gal2eq(l, b) {
  const aN = 192.85948 * D2R, dN = 27.12825 * D2R, lN = 122.93192 * D2R;
  l *= D2R; b *= D2R;
  const sd = Math.sin(dN) * Math.sin(b) + Math.cos(dN) * Math.cos(b) * Math.cos(lN - l);
  const y = Math.cos(b) * Math.sin(lN - l), x = Math.cos(dN) * Math.sin(b) - Math.sin(dN) * Math.cos(b) * Math.cos(lN - l);
  return [((aN + Math.atan2(y, x)) / D2R + 360) % 360, Math.asin(sd) / D2R];
}
/** Ecliptic longitude → RA, Dec. @param {number} lam */
function ecl2eq(lam) {
  const e = 23.4393 * D2R;
  lam *= D2R;
  return [((Math.atan2(Math.cos(e) * Math.sin(lam), Math.cos(lam)) / D2R) + 360) % 360, Math.asin(Math.sin(e) * Math.sin(lam)) / D2R];
}

/** SVG path through projected points, broken where it jumps across the map edge. @param {number[][]} pts */
function path(pts, jump = 1.5) {
  let d = '', prev = null;
  for (const [x, y] of pts) {
    d += (prev && Math.abs(x - prev[0]) < jump ? 'L' : 'M') + x.toFixed(2) + ' ' + y.toFixed(2);
    prev = [x, y];
  }
  return d;
}

/** @param {number} ra */
function raLabel(ra) {
  const h = (((ra % 360) + 360) % 360) / 15, hh = Math.floor(h), mm = Math.round((h - hh) * 60);
  return mm === 60 ? `${hh + 1}h` : mm ? `${hh}h${String(mm).padStart(2, '0')}m` : `${hh}h`;
}
/** @param {number} dec @param {number} step */
function decLabel(dec, step) {
  const s = dec < 0 ? '−' : '+', a = Math.abs(dec);
  if (step >= 1) return `${s}${Math.round(a)}°`;
  const d = Math.floor(a + 1e-9), m = Math.round((a - d) * 60);
  return `${s}${d}°${String(m).padStart(2, '0')}′`;
}

/**
 * @typedef {{id:string, title:string, synthetic?:boolean, kind?:string, regions:any[]}} SkyDataset
 * @typedef {{post:any, n:number}} SkyCell
 */
export class SkyMap {
  /**
   * @param {HTMLElement} box
   * @param {{onDataset:(id:string)=>void, onRegion:(id:string, add:boolean)=>void, onOpen:(id:string)=>void, onWhole?:()=>void}} cb
   */
  constructor(box, cb) {
    this.box = box;
    this.cb = cb;
    /** @type {SkyDataset[]} */ this.datasets = [];
    /** @type {string|null} */ this.focus = null;
    /** @type {string|null} */ this.sel = null;
    /** @type {Record<string, SkyCell>} */ this.cells = {};
    /** dataset marked as the current one on the whole sky @type {string|null} */ this.current = null;
    /** the local view's full extent, and what is shown of it: x, y, w, h */
    this.base = [0, 0, 1, 1];
    this.vb = [0, 0, 1, 1];
    box.classList.add('skymap');
    box.innerHTML = `<svg></svg><div class="sky-tip" hidden></div>
      <div class="sky-zoom" hidden><button type="button" class="icon" data-z="in" title="Zoom in (+)" aria-label="Zoom in">+</button><button type="button" class="icon" data-z="out" title="Zoom out (−)" aria-label="Zoom out">−</button><button type="button" class="icon" data-z="fit" title="Show all (0)" aria-label="Show all">⤢</button></div>
      <div class="sky-bar"><button type="button" class="text" data-whole>← whole sky</button><span class="sky-note"></span></div>`;
    this.svg = /** @type {SVGSVGElement} */ (box.querySelector('svg'));
    this.tip = /** @type {HTMLElement} */ (box.querySelector('.sky-tip'));
    this.note = /** @type {HTMLElement} */ (box.querySelector('.sky-note'));
    this.zoomBox = /** @type {HTMLElement} */ (box.querySelector('.sky-zoom'));
    /** @type {HTMLButtonElement} */ (box.querySelector('[data-whole]')).onclick = () => this.cb.onWhole ? this.cb.onWhole() : this.show(null);
    this.zoomBox.querySelectorAll('button').forEach((b) => {
      b.onclick = () => { const z = /** @type {HTMLElement} */ (b).dataset.z; z === 'fit' ? this.fit() : this.zoomBy(z === 'in' ? 0.6 : 1 / 0.6); };
    });
    this.svg.addEventListener('pointerleave', () => { this.tip.hidden = true; });
    this.#panZoom();
  }

  get local() { return !!this.focus; }

  /** Zoom the local view about a point (svg units; default the middle). @param {number} f below 1 zooms in @param {number[]} [at] */
  zoomBy(f, at) {
    if (!this.focus) return;
    const [x, y, w, h] = this.vb, [, , bw] = this.base;
    const nw = Math.min(Math.max(w * f, bw / 40), bw * 1.2), k = nw / w;
    const [ax, ay] = at || [x + w / 2, y + h / 2];
    this.#setVB([ax - (ax - x) * k, ay - (ay - y) * k, w * k, h * k]);
  }

  /** Show the whole local view again. */
  fit() { if (this.focus) this.#setVB(this.base); }

  /** @param {number[]} vb */
  #setVB(vb) {
    this.vb = vb.slice();
    this.svg.setAttribute('viewBox', vb.map((v) => v.toFixed(2)).join(' '));
    const zoomed = vb[2] < this.base[2] * 0.98;
    this.svg.classList.toggle('zoomed', zoomed);
    // text and marks keep their size on screen as you zoom
    this.svg.style.setProperty('--k', String(vb[2] / this.base[2]));
  }

  /** screen px → svg units, for the current viewBox. @param {number} cx @param {number} cy */
  #toSvg(cx, cy) {
    const m = this.svg.getScreenCTM();
    if (!m) return [0, 0];
    const p = new DOMPoint(cx, cy).matrixTransform(m.inverse());
    return [p.x, p.y];
  }

  #panZoom() {
    const svg = this.svg;
    /** @type {Map<number, {x:number, y:number}>} */ const pts = new Map();
    let moved = 0, pinch = 0;
    svg.addEventListener('wheel', (e) => {
      if (!this.focus) return;
      e.preventDefault();
      this.zoomBy(Math.exp(e.deltaY * (e.deltaMode ? 0.05 : 0.0015)), this.#toSvg(e.clientX, e.clientY));
    }, { passive: false });
    svg.addEventListener('pointerdown', (e) => {
      if (!this.focus || e.button > 0) return;
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      moved = 0;
      if (pts.size === 2) { const [a, b] = [...pts.values()]; pinch = Math.hypot(a.x - b.x, a.y - b.y); }
    });
    svg.addEventListener('pointermove', (e) => {
      const p = pts.get(e.pointerId);
      if (!p || !this.focus) return;
      if (pts.size === 1) {
        const dx = e.clientX - p.x, dy = e.clientY - p.y;
        moved += Math.abs(dx) + Math.abs(dy);
        if (moved > 4) {
          if (!svg.hasPointerCapture(e.pointerId)) svg.setPointerCapture(e.pointerId);
          const r = svg.getBoundingClientRect(), s = Math.max(this.vb[2] / r.width, this.vb[3] / r.height);
          this.#setVB([this.vb[0] - dx * s, this.vb[1] - dy * s, this.vb[2], this.vb[3]]);
          this.tip.hidden = true;
        }
      } else if (pts.size === 2) {
        const [a, b] = [...pts.values()];
        const others = a === p ? b : a;
        const d = Math.hypot(e.clientX - others.x, e.clientY - others.y);
        if (pinch && d) this.zoomBy(pinch / d, this.#toSvg((e.clientX + others.x) / 2, (e.clientY + others.y) / 2));
        pinch = d;
        moved = 99;
      }
      p.x = e.clientX; p.y = e.clientY;
    });
    const up = (/** @type {PointerEvent} */ e) => { pts.delete(e.pointerId); if (pts.size < 2) pinch = 0; };
    svg.addEventListener('pointerup', up);
    svg.addEventListener('pointercancel', up);
    // a drag is not a click on the region it ended on
    svg.addEventListener('click', (e) => { if (moved > 4) { e.stopPropagation(); e.preventDefault(); } }, true);
  }

  /** @param {SkyDataset[]} ds */
  setDatasets(ds) { this.datasets = ds.filter((d) => d.regions.some((r) => r.sky?.length)); }

  /** Light up a dataset's mark on the whole sky (hovering its name). @param {string|null} id */
  hint(id) { this.svg.querySelectorAll('.ds').forEach((el) => el.classList.toggle('hint', /** @type {any} */ (el).dataset.d === id)); }

  /** @param {Record<string, SkyCell>} cells */
  setCells(cells) { this.cells = cells || {}; if (this.focus) this.#local(); }

  /** @param {string|null} id dataset to zoom into, or null for the whole sky @param {string|null} [sel] */
  show(id, sel = null) {
    this.focus = id && this.datasets.some((d) => d.id === id) ? id : null;
    this.sel = sel;
    this.tip.hidden = true;
    /** @type {HTMLElement} */ (this.box.querySelector('[data-whole]')).hidden = !this.focus;
    this.zoomBox.hidden = !this.focus;
    this.box.classList.toggle('local', !!this.focus);
    this.svg.style.removeProperty('--k');
    this.svg.classList.remove('zoomed');
    if (this.focus) this.#local(); else this.#whole();
  }

  /** @param {string|null} sel */
  select(sel) {
    this.sel = sel;
    const set = new Set((sel || '').split('+'));
    this.svg.querySelectorAll('[data-r]').forEach((el) => el.classList.toggle('sel', set.has(/** @type {any} */ (el).dataset.r) || sel === 'mosaic'));
  }

  #whole() {
    const k = 100, W = 2 * Math.SQRT2 * k, H = Math.SQRT2 * k;
    const P = (/** @type {number} */ ra, /** @type {number} */ dec) => hammer(ra, dec).map((v) => v * k);
    let g = '';
    // outline and grid
    const edge = [];
    for (let d = -90; d <= 90; d += 2) edge.push(P(180.0001, d));
    for (let d = 90; d >= -90; d -= 2) edge.push(P(179.9999, d));
    g += `<path class="rim" d="${path(edge, 1e9)}Z"/>`;
    for (let dec = -60; dec <= 60; dec += 30) {
      const pts = [];
      for (let ra = 180; ra >= -180; ra -= 3) pts.push(P(ra + 1e-6, dec));
      g += `<path class="grat" d="${path(pts, 1e9)}"/>`;
      if (dec) g += `<text class="lab" x="${P(179.99, dec)[0] - 4}" y="${P(180, dec)[1] + 3}" text-anchor="end">${decLabel(dec, 30)}</text>`;
    }
    for (let ra = 0; ra < 360; ra += 30) {
      const pts = [];
      for (let dec = -90; dec <= 90; dec += 3) pts.push(P(ra, dec));
      g += `<path class="grat${ra === 0 ? ' zero' : ''}" d="${path(pts, 1e9)}"/>`;
      if (ra % 60 === 0) { const [x, y] = P(ra, 0); g += `<text class="lab" x="${x + 2}" y="${y - 2}">${raLabel(ra)}</text>`; }
    }
    // the Milky Way and the ecliptic
    const mw = [], ec = [];
    for (let l = 0; l <= 360; l += 1.5) mw.push(P(...gal2eq(l, 0)));
    for (let l = 0; l <= 360; l += 1.5) ec.push(P(...ecl2eq(l)));
    g += `<path class="mw" d="${path(mw, 30)}"/><path class="ecl" d="${path(ec, 30)}"/>`;
    { const [x, y] = P(...gal2eq(60, 0)); g += `<text class="lab mwl" x="${x + 4}" y="${y}">milky way</text>`; }
    { const [x, y] = P(...ecl2eq(135)); g += `<text class="lab ecll" x="${x + 4}" y="${y + 9}">ecliptic</text>`; }
    // datasets: a ring at the centre of their footprint, the footprint itself
    for (const d of this.datasets) {
      const pts = d.regions.flatMap((r) => r.sky || []);
      const c = centroid(pts), [x, y] = P(c[0], c[1]);
      const lab = d.title.length > 30 ? d.title.slice(0, 29) + '…' : d.title;
      g += `<g class="ds${d.synthetic ? ' syn' : ''}${d.id === this.current ? ' cur' : ''}" data-d="${d.id}" tabindex="0" role="button" aria-label="${esc(d.title)}">
        <circle cx="${x}" cy="${y}" r="9" class="hit"/><circle cx="${x}" cy="${y}" r="3.2" class="ring"/>
        <text class="dl" x="${x + 8}" y="${y - 6}">${esc(lab)}</text></g>`;
    }
    this.svg.setAttribute('viewBox', `${-W - 6} ${-H - 6} ${2 * W + 12} ${2 * H + 12}`);
    this.svg.innerHTML = g;
    // labels of datasets that sit close together would collide: stack them
    const seen = /** @type {number[][]} */ ([]);
    this.svg.querySelectorAll('.ds .dl').forEach((t) => {
      const x = +(/** @type {any} */ (t).getAttribute('x')), y = +(/** @type {any} */ (t).getAttribute('y'));
      let yy = y;
      while (seen.some(([a, b]) => Math.abs(a - x) < 110 && Math.abs(b - yy) < 10)) yy += 11;
      seen.push([x, yy]);
      t.setAttribute('y', String(yy));
    });
    this.note.textContent = this.datasets.length ? 'where the data here was taken · click a ring to see its regions' : 'no data with sky positions yet';
    this.svg.querySelectorAll('.ds').forEach((el) => {
      const id = /** @type {any} */ (el).dataset.d;
      const go = () => { this.cb.onDataset(id); };
      el.addEventListener('click', go);
      el.addEventListener('keydown', (e) => { if (/** @type {KeyboardEvent} */ (e).key === 'Enter') go(); });
    });
  }

  #local() {
    const d = this.datasets.find((x) => x.id === this.focus);
    if (!d) return;
    const regs = d.regions.filter((r) => r.sky?.length && (r.id !== 'mosaic' || d.regions.length === 1));
    const all = regs.flatMap((r) => r.sky);
    const [ra0, dec0] = centroid(all), cs = Math.cos(dec0 * D2R);
    const L = (/** @type {number[]} */ p) => [-wrap180(p[0] - ra0) * cs, -(p[1] - dec0)];
    const xy = all.map(L);
    let x0 = Math.min(...xy.map((p) => p[0])), x1 = Math.max(...xy.map((p) => p[0]));
    let y0 = Math.min(...xy.map((p) => p[1])), y1 = Math.max(...xy.map((p) => p[1]));
    const span = Math.max(x1 - x0, y1 - y0) || 0.01, pad = span * 0.14;
    x0 -= pad; x1 += pad; y0 -= pad; y1 += pad;
    const k = 600 / Math.max(x1 - x0, (y1 - y0) * 1.4); // svg units per degree
    const S = (/** @type {number[]} */ p) => { const [x, y] = L(p); return [(x - x0) * k, (y - y0) * k]; };
    const W = (x1 - x0) * k, H = (y1 - y0) * k;
    let g = '';
    // grid at a round step, labels on the left and bottom edges
    const step = [1 / 60, 2 / 60, 5 / 60, 10 / 60, 0.25, 0.5, 1, 2, 5, 10].find((s) => (y1 - y0) / s <= 6) || 10;
    for (let dec = Math.ceil((dec0 - y1) / step) * step; dec <= dec0 - y0; dec += step) {
      const y = (-(dec - dec0) - y0) * k;
      g += `<line class="grat" x1="0" x2="${W}" y1="${y}" y2="${y}"/><text class="lab" x="4" y="${y - 3}">${decLabel(dec, step)}</text>`;
    }
    const rstep = step / cs <= 1 / 60 ? 1 / 60 : [1 / 60, 2 / 60, 5 / 60, 10 / 60, 0.25, 0.5, 1, 2, 5, 10, 15, 30].find((s) => s >= step / cs) || 30;
    const raLo = ra0 + x0 / cs * -1, raHi = ra0 - x1 / cs;
    for (let ra = Math.ceil(Math.min(raLo, raHi) / rstep) * rstep; ra <= Math.max(raLo, raHi); ra += rstep) {
      const x = (-wrap180(ra - ra0) * cs - x0) * k;
      g += `<line class="grat" y1="0" y2="${H}" x1="${x}" x2="${x}"/><text class="lab" x="${x + 3}" y="${H - 4}">${raLabel(ra)}</text>`;
    }
    // regions
    const many = regs.length > 24;
    for (const r of regs) {
      const pts = r.sky.map(S);
      const c = [pts.reduce((a, p) => a + p[0], 0) / pts.length, pts.reduce((a, p) => a + p[1], 0) / pts.length];
      const cell = this.cells[r.id];
      g += `<g class="reg${cell ? ' has' : ''}${r.ready ? ' ready' : ''}" data-r="${r.id}" tabindex="0" role="button" aria-label="${esc(r.name)}">
        <path d="M${pts.map((p) => p.map((v) => v.toFixed(1)).join(' ')).join('L')}Z"/>
        ${cell ? `<circle cx="${c[0]}" cy="${c[1]}" r="2.2" class="dot"/>` : ''}
        ${many ? '' : `<text class="rl" x="${c[0]}" y="${c[1] + (cell ? 12 : 3)}" text-anchor="middle">${esc(r.id.replace('WFI', ''))}</text>`}</g>`;
    }
    // scale bar
    const bar = [1 / 60, 2 / 60, 5 / 60, 10 / 60, 0.5, 1, 2, 5].find((s) => s * k > W / 8) || 1;
    const bl = bar * k;
    g += `<g class="scale"><line x1="${W - bl - 10}" x2="${W - 10}" y1="14" y2="14"/><text class="lab" x="${W - 10}" y="10" text-anchor="end">${bar < 1 ? Math.round(bar * 60) + '′' : bar + '°'}</text></g>`;
    g += `<g class="compass" transform="translate(${W - 26} ${H - 28})"><text class="lab" x="0" y="-8" text-anchor="middle">N</text><line x1="0" y1="-5" x2="0" y2="9"/><line x1="0" y1="9" x2="-14" y2="9"/><text class="lab" x="-18" y="12" text-anchor="end">E</text></g>`;
    const keep = this.svg.dataset.focus === d.id && this.svg.classList.contains('zoomed') ? this.vb : null;
    this.svg.dataset.focus = d.id;
    this.base = [0, 0, W, H];
    this.svg.innerHTML = g;
    this.#setVB(keep || this.base);
    const posts = Object.values(this.cells).reduce((a, c) => a + c.n, 0);
    const ready = regs.filter((r) => r.ready).length;
    this.note.innerHTML = `<span>${regs.length} region${regs.length === 1 ? '' : 's'}</span>`
      + (ready ? `<span><i class="key ready"></i>${ready} downloaded, open in seconds</span>` : '')
      + (posts ? `<span><i class="key has"></i>${posts} picture${posts === 1 ? '' : 's'} made</span>` : '')
      + `<span>${regs.length > 30 ? 'scroll or pinch to zoom · ' : ''}click to choose, double-click to open${regs.length > 1 ? ' · shift-click joins up to 9' : ''}</span>`;
    this.select(this.sel);
    this.svg.querySelectorAll('.reg').forEach((el) => {
      const id = /** @type {any} */ (el).dataset.r;
      el.addEventListener('click', (e) => this.cb.onRegion(id, e.shiftKey || e.metaKey || e.ctrlKey));
      el.addEventListener('dblclick', () => this.cb.onOpen(id));
      el.addEventListener('keydown', (e) => { if (/** @type {KeyboardEvent} */ (e).key === 'Enter') this.cb.onOpen(id); });
      el.addEventListener('pointerenter', (e) => this.#hover(id, /** @type {PointerEvent} */ (e), regs));
      el.addEventListener('pointermove', (e) => this.#place(/** @type {PointerEvent} */ (e)));
      el.addEventListener('focus', () => this.#hover(id, null, regs));
    });
  }

  /** @param {string} id @param {PointerEvent|null} e @param {any[]} regs */
  #hover(id, e, regs) {
    const r = regs.find((x) => x.id === id), cell = this.cells[id];
    if (!r) return;
    const tip = this.tip;
    tip.innerHTML = cell
      ? `<img src="/img/${cell.post.id}.t.jpg" alt=""><b>${esc(cell.post.title || 'untitled')}</b><span>@${esc(cell.post.author)} · ${cell.n} picture${cell.n === 1 ? '' : 's'} here</span><span class="faint">${esc(r.name.toLowerCase())}</span>`
      : `<b>${esc(r.name.toLowerCase())}</b><span class="faint">no pictures yet · double-click to develop the first</span>`;
    tip.hidden = false;
    if (e) this.#place(e);
    else { tip.style.left = '12px'; tip.style.top = '12px'; }
  }

  /** @param {PointerEvent} e */
  #place(e) {
    const b = this.box.getBoundingClientRect(), t = this.tip;
    const tw = t.offsetWidth, th = t.offsetHeight;
    let x = e.clientX - b.left + 14, y = e.clientY - b.top + 14;
    if (x + tw > b.width) x = e.clientX - b.left - tw - 14;
    if (y + th > b.height) y = Math.max(0, e.clientY - b.top - th - 14);
    t.style.left = x + 'px';
    t.style.top = y + 'px';
  }
}

/** Mean position; RA averaged on the circle. @param {number[][]} pts */
function centroid(pts) {
  if (!pts.length) return [0, 0];
  let sx = 0, sy = 0, d = 0;
  for (const [a, b] of pts) { sx += Math.cos(a * D2R); sy += Math.sin(a * D2R); d += b; }
  return [((Math.atan2(sy, sx) / D2R) + 360) % 360, d / pts.length];
}
/** @param {string} s */
const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c] || c);
