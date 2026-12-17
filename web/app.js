// @ts-check
// UI glue. Image math lives in Go (core/pipeline) and the shader (gl.js).
import { Viewer, weights, hueRGB } from './gl.js';
import { Intro } from './intro.js';
import * as Plate from './plate.js';
import { SkyMap } from './skymap.js';
import { applyBrand } from './brand.js';
import * as FullRes from './fullres.js';
applyBrand();

/** @param {string} s @returns {any} */
const $ = (s) => document.querySelector(s);
/** @param {string} s @param {ParentNode} [root] @returns {any[]} */
const $$ = (s, root = document) => [...root.querySelectorAll(s)];
const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)').matches;
const phone = () => innerWidth <= 760;

/** @type {any} */ let info = null;    // FrameInfo from the server
/** @type {any} */ let params = null;  // the recipe (pipeline.Params JSON)
/** @type {any} */ let auto = null;    // server's auto params for this frame
let mode = localStorage.getItem('mode') || 'guided';
/** @type {string[]} */ let undo = [];
/** @type {string[]} */ let redo = [];
let lastCommitted = '';
/** @type {number[]} */ let hueBase = []; // hues before the shift slider
let shiftValue = 0;
let aspect = 'none';
let comparing = false;
/** @type {string|null} */ let remixOf = null; // post this edit started from
/** @type {{id:string, params:string}|null} */ let lastPost = null;
/** @type {Intro|null} */ let intro = null;

const viewer = new Viewer($('#gl'));
{
  const q = new URLSearchParams(location.search).get('q');
  const conn = /** @type {any} */ (navigator).connection;
  viewer.q8 = q === '8' || (q !== '16' && (matchMedia('(pointer: coarse)').matches || !!conn?.saveData || /2g|3g/.test(conn?.effectiveType || '')));
}

// ---------- small helpers -----------------------------------------------------

/** @param {number|null|undefined} v @param {number} [d] */
const fmt = (v, d = 3) => {
  if (v == null || !isFinite(v)) return '—';
  const a = Math.abs(v);
  if (a !== 0 && (a < 1e-3 || a >= 1e5)) return v.toExponential(d - 1);
  return v.toFixed(Math.max(0, d - Math.max(0, Math.floor(Math.log10(a || 1)) + 1)));
};
/** @param {number} v */
const signed = (v, d = 2) => (v > 0 ? '+' : v < 0 ? '−' : '±') + Math.abs(v).toFixed(d);
/** @param {number} n */
const bytes = (n) => (n > 1e9 ? (n / 1e9).toFixed(1) + ' GB' : n > 1e6 ? (n / 1e6).toFixed(1) + ' MB' : (n / 1e3).toFixed(0) + ' kB');
const clone = (/** @type {any} */ o) => JSON.parse(JSON.stringify(o));
const wrap = (/** @type {number} */ h) => ((h % 360) + 360) % 360;
/** @param {number} h */
const cssHue = (h) => `rgb(${hueRGB(h).map((v) => Math.round(v * 255)).join(',')})`;

let toastTimer = 0;
/** @param {string} msg @param {{label:string, fn:()=>void}} [action] */
function toast(msg, action) {
  const t = $('#toast');
  t.textContent = msg;
  if (action) {
    const b = document.createElement('button');
    b.className = 'text accent';
    b.textContent = action.label;
    b.onclick = () => { action.fn(); t.classList.remove('on'); };
    t.append(b);
  }
  t.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('on'), action ? 6000 : 2600);
}

// ---------- params → GPU ------------------------------------------------------

/** @param {any} p */
function frameRect(p) { return p.crop || [0, 0, info.w, info.h]; }

/** @param {any} p */
function toUniforms(p) {
  const sc = info.scales;
  const hues = p.ch.map((/** @type {any} */ c) => (p.stg.co ? c.h : -1));
  return {
    black: p.ch.map((/** @type {any} */ c, /** @type {number} */ i) => c.b / sc[i]),
    white: p.ch.map((/** @type {any} */ c, /** @type {number} */ i) => c.w / sc[i]),
    sigma: info.stats.map((/** @type {any} */ s, /** @type {number} */ i) => s.sigma / sc[i]),
    bg: info.stats.map((/** @type {any} */ s, /** @type {number} */ i) => s.background.map((/** @type {number} */ v) => v / sc[i])),
    q: info.q8 && {
      lo: info.q8.map((/** @type {any} */ q, /** @type {number} */ i) => q.lo / sc[i]),
      k: info.q8.map((/** @type {any} */ q, /** @type {number} */ i) => q.k / sc[i]),
      a: info.q8.map((/** @type {any} */ q) => q.a),
    },
    w: weights(hues, p.ch.map((/** @type {any} */ c) => c.on)),
    expo: 2 ** p.ex, soft: p.soft, sat: p.sat, hl: p.hl, dn: p.dn, sh: p.sh || 0, vig: p.vig || 0,
    sr: p.sr || 0, shp: p.shp || 0, tmp: p.tmp || 0, sky: p.sky || 0,
    frame: frameRect(p),
    stretch: ['asinh', 'log', 'sqrt', 'linear'].indexOf(p.st),
    preserve: p.pc,
    stages: p.stg,
  };
}

// ---------- state, undo, recipe URL ---------------------------------------------

let commitTimer = 0;
/** @param {boolean} [now] */
function changed(now) {
  if (!comparing && !intro) viewer.setUniforms(toUniforms(params));
  syncControls();
  clearTimeout(commitTimer);
  if (now) commit();
  else commitTimer = setTimeout(commit, 400);
}

function commit() {
  if (!params) return;
  const s = JSON.stringify(params);
  if (s === lastCommitted) return;
  if (lastCommitted) undo.push(lastCommitted);
  if (undo.length > 200) undo.shift();
  redo = [];
  lastCommitted = s;
  $('#btnUndo').hidden = undo.length === 0;
  writeHash();
}

/** @param {1|-1} dir */
function undoRedo(dir) {
  const from = dir < 0 ? undo : redo, to = dir < 0 ? redo : undo;
  const s = from.pop();
  if (!s) return;
  to.push(lastCommitted);
  lastCommitted = s;
  params = JSON.parse(s);
  rebase();
  viewer.setUniforms(toUniforms(params));
  if (params.crop) fitViewToCrop();
  else setAspect('none', true);
  syncControls();
  writeHash();
  $('#btnUndo').hidden = undo.length === 0;
}

const round = (/** @type {string} */ _k, /** @type {any} */ v) => (typeof v === 'number' ? +v.toPrecision(5) : v);
/** @param {any} p */
const encodeRecipe = (p) => btoa(unescape(encodeURIComponent(JSON.stringify(p, round)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
/** @param {string} s */
const decodeRecipe = (s) => JSON.parse(decodeURIComponent(escape(atob(s.replace(/-/g, '+').replace(/_/g, '/')))));

function writeHash() {
  if (!info) return;
  const h = new URLSearchParams({ d: info.dataset.id, g: info.region.id, p: encodeRecipe(params) });
  if (remixOf) h.set('remix', remixOf);
  history.replaceState(null, '', location.pathname + location.search + '#' + h.toString());
}

function readHash() {
  const h = new URLSearchParams(location.hash.slice(1));
  const d = h.get('d'), g = h.get('g'), p = h.get('p');
  if (!d || !g) return null;
  let recipe = null;
  try { recipe = p ? decodeRecipe(p) : null; } catch { toast('The recipe in this link is damaged; using auto settings.'); }
  return { d, g, recipe, remix: h.get('remix'), view: h.get('view') === '1' };
}

// ---------- caption: one line explaining whatever you're touching ---------------

/** @type {Record<string,string>} */
const hints = {
  guided: 'Drag to pan, scroll or pinch to zoom. Point at a control to see what it does.',
  geek: '',
};
/** @param {string|null} text */
function caption(text) { $('#caption').textContent = text || hints[mode]; }
$('#panel').addEventListener('pointerover', (/** @type {PointerEvent} */ e) => {
  const el = /** @type {HTMLElement|null} */ (/** @type {HTMLElement} */ (e.target).closest('[data-why]'));
  caption(el ? el.dataset.why || null : null);
});
$('#panel').addEventListener('focusin', (/** @type {FocusEvent} */ e) => {
  const el = /** @type {HTMLElement|null} */ (/** @type {HTMLElement} */ (e.target).closest('[data-why]'));
  if (el) caption(el.dataset.why || null);
});
$('#panel').addEventListener('pointerleave', () => caption(null));

// ---------- light pad: exposure ↑, contrast → -------------------------------------

const pad = $('#pad');
const padSvg = pad.querySelector('svg');
{
  let g = '';
  for (let k = 1; k < 8; k++) g += `<line class="grid" x1="${k * 25}" y1="0" x2="${k * 25}" y2="120"/>`;
  for (let k = 1; k < 4; k++) g += `<line class="grid" x1="0" y1="${k * 30}" x2="200" y2="${k * 30}"/>`;
  g += `<rect class="axis" x="0" y="0" width="200" height="120" fill="none"/>
    <line class="axis" x1="100" y1="0" x2="100" y2="120"/><line class="axis" x1="0" y1="60" x2="200" y2="60"/>
    <line class="cross" id="padH" x1="0" x2="200"/><line class="cross" id="padV" y1="0" y2="120"/>
    <circle class="dot" id="padDot" r="4"/>
    <text class="lab" x="4" y="116">soft</text><text class="lab" x="196" y="116" text-anchor="end">punchy</text>
    <text class="lab" x="104" y="10">brighter</text>`;
  padSvg.innerHTML = g;
}
// contrast c ∈ [-1,1] ↔ softening relative to auto: β = β_auto · 4^c
const contrastOf = () => Math.log(params.soft / auto.soft) / Math.log(4);
function syncPad() {
  const c = Math.min(Math.max(contrastOf(), -1), 1), e = Math.min(Math.max(params.ex, -2), 2);
  const x = (c + 1) * 100, y = (1 - (e + 2) / 4) * 120;
  const s = (/** @type {string} */ id, /** @type {Record<string,number>} */ a) => { for (const k in a) padSvg.querySelector(id).setAttribute(k, String(a[k])); };
  s('#padDot', { cx: x, cy: y });
  s('#padH', { y1: y, y2: y });
  s('#padV', { x1: x, x2: x });
  $('#padE').textContent = signed(params.ex) + ' EV';
  $('#padB').textContent = fmt(params.soft);
}
/** @param {PointerEvent} e */
function padSet(e) {
  const r = padSvg.getBoundingClientRect();
  const fx = Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1);
  const fy = Math.min(Math.max((e.clientY - r.top) / r.height, 0), 1);
  params.soft = auto.soft * 4 ** (fx * 2 - 1);
  params.ex = +((1 - fy) * 4 - 2).toFixed(3);
  changed();
}
pad.addEventListener('pointerdown', (/** @type {PointerEvent} */ e) => { if (!params) return; pad.setPointerCapture(e.pointerId); padSet(e); });
pad.addEventListener('pointermove', (/** @type {PointerEvent} */ e) => { if (pad.hasPointerCapture(e.pointerId)) padSet(e); });
pad.addEventListener('pointerup', () => commit());
pad.addEventListener('dblclick', () => { if (!params) return; params.ex = 0; params.soft = auto.soft; changed(true); });
pad.addEventListener('keydown', (/** @type {KeyboardEvent} */ e) => {
  if (!params) return;
  const st = e.shiftKey ? 0.25 : 0.05;
  const c = contrastOf();
  if (e.key === 'ArrowUp') params.ex = Math.min(2, params.ex + st);
  else if (e.key === 'ArrowDown') params.ex = Math.max(-2, params.ex - st);
  else if (e.key === 'ArrowRight') params.soft = auto.soft * 4 ** Math.min(1, c + st);
  else if (e.key === 'ArrowLeft') params.soft = auto.soft * 4 ** Math.max(-1, c - st);
  else return;
  e.preventDefault();
  e.stopPropagation();
  changed();
});

// ---------- spectrum ribbon: filters as nodes on the color line ----------------------

// x ∈ [0,200] ↔ hue: violet at the left, through blue, green, yellow, to red at 3/4
const hueAt = (/** @type {number} */ x) => wrap(270 - (x / 200) * 360);
const xOfHue = (/** @type {number} */ h) => (h < 0 ? 100 : (wrap(270 - h) / 360) * 200);
const ribbon = $('#ribbon svg');

function buildRibbon() {
  let stops = '';
  for (let k = 0; k <= 24; k++) stops += `<stop offset="${k / 24}" stop-color="${cssHue(hueAt((k / 24) * 200))}"/>`;
  let s = `<defs><linearGradient id="spec" x1="0" x2="1">${stops}</linearGradient></defs>
    <line class="line" x1="0" y1="18" x2="200" y2="18" stroke="url(#spec)"/>`;
  for (let k = 0; k <= 8; k++) s += `<line class="tick" x1="${k * 25}" y1="14" x2="${k * 25}" y2="22"/>`;
  info.channels.forEach((/** @type {any} */ ch, /** @type {number} */ i) => {
    s += `<g data-i="${i}"><line class="stem" y1="18" y2="30"/><circle class="node" cy="18" r="5"/>
      <text y="40" text-anchor="middle">${ch.filter}</text></g>`;
  });
  ribbon.innerHTML = s;
  $$('g[data-i]', ribbon).forEach((g) => {
    const i = +g.dataset.i;
    const node = g.querySelector('.node');
    node.addEventListener('pointerdown', (/** @type {PointerEvent} */ e) => { node.setPointerCapture(e.pointerId); e.preventDefault(); });
    node.addEventListener('pointermove', (/** @type {PointerEvent} */ e) => {
      if (!node.hasPointerCapture(e.pointerId)) return;
      const r = ribbon.getBoundingClientRect();
      params.ch[i].h = Math.round(hueAt(Math.min(Math.max((e.clientX - r.left) / r.width, 0), 0.9999) * 200));
      params.mood = 'custom';
      rebase();
      changed();
    });
    node.addEventListener('pointerup', () => commit());
    node.addEventListener('dblclick', () => { params.ch[i].on = !params.ch[i].on; changed(true); });
  });
}
function syncRibbon() {
  $$('g[data-i]', ribbon).forEach((g) => {
    const c = params.ch[+g.dataset.i];
    const x = String(xOfHue(c.h));
    const node = g.querySelector('.node');
    node.setAttribute('cx', x);
    node.setAttribute('fill', params.sat === 0 ? '#bbbbbb' : cssHue(c.h));
    node.classList.toggle('off', !c.on);
    g.querySelector('.stem').setAttribute('x1', x);
    g.querySelector('.stem').setAttribute('x2', x);
    g.querySelector('text').setAttribute('x', x);
  });
}

// ---------- moods, shift, surprise --------------------------------------------------

/** @param {any} mood (mirror of core/color.Hues) */
function moodHues(mood) {
  const lam = info.channels.map((/** @type {any} */ c) => c.wavelengthUm);
  if (lam.length === 1) return [-1];
  let s = mood.short, l = mood.long;
  if (lam.length === 2) { s -= 25; l += 30; }
  const h = new Array(lam.length);
  byWavelength().forEach((ci, rank) => { h[ci] = wrap(s + ((l - s) * rank) / (lam.length - 1)); });
  return h;
}
const byWavelength = () => info.channels.map((/** @type {any} */ _, /** @type {number} */ i) => i)
  .sort((/** @type {number} */ a, /** @type {number} */ b) => info.channels[a].wavelengthUm - info.channels[b].wavelengthUm);

function rebase() { hueBase = params.ch.map((/** @type {any} */ c) => c.h); shiftValue = 0; }

/** @param {string} id */
function applyMood(id) {
  const m = info.moods.find((/** @type {any} */ m) => m.id === id);
  if (id === 'source' || !m) {
    params.mood = 'source';
    params.ch.forEach((/** @type {any} */ c, /** @type {number} */ i) => { c.h = auto.ch[i].h; });
    params.sat = auto.sat;
  } else {
    params.mood = id;
    const h = moodHues(m);
    params.ch.forEach((/** @type {any} */ c, /** @type {number} */ i) => { c.h = h[i]; });
    params.sat = m.sat;
  }
  rebase();
  changed(true);
}

function buildMoods() {
  const box = $('#moods');
  box.textContent = '';
  const list = info.prestretched ? [{ id: 'source', name: 'source', desc: 'Colors exactly as published.' }, ...info.moods] : info.moods;
  for (const m of list) {
    const b = document.createElement('button');
    b.dataset.mood = m.id;
    b.textContent = m.name.toLowerCase();
    b.dataset.why = m.desc;
    b.onclick = () => applyMood(m.id);
    box.append(b);
  }
}

function surprise() {
  if (!params || info.prestretched) return;
  const n = info.channels.length;
  const start = Math.random() * 360, span = (120 + Math.random() * 200) * (Math.random() < 0.5 ? -1 : 1);
  byWavelength().forEach((ci, rank) => { params.ch[ci].h = Math.round(wrap(start + (span * rank) / Math.max(1, n - 1))); params.ch[ci].on = true; });
  params.sat = +(0.9 + Math.random() * 0.9).toFixed(2);
  params.sh = +(Math.random() * 0.6 - 0.1).toFixed(2);
  params.vig = +(Math.random() * 0.5).toFixed(2);
  params.mood = 'custom';
  rebase();
  changed(true);
  toast('A random palette. Same data, different colors.', { label: 'Undo', fn: () => undoRedo(-1) });
}
$('#btnSurprise').onclick = surprise;

// ---------- sliders ------------------------------------------------------------------

/** @type {Record<string, {get:()=>number, set:(v:number)=>void, out:(v:number)=>string, reset:()=>number}>} */
const sliders = {
  shift: {
    get: () => shiftValue,
    set: (v) => {
      shiftValue = v;
      params.ch.forEach((/** @type {any} */ c, /** @type {number} */ i) => { c.h = hueBase[i] < 0 ? -1 : Math.round(wrap(hueBase[i] + v)); });
      if (v) params.mood = 'custom';
    },
    out: (v) => (v > 0 ? '+' : '') + Math.round(v) + '°',
    reset: () => 0,
  },
  sat: { get: () => params.sat, set: (v) => { params.sat = v; }, out: (v) => v.toFixed(2), reset: () => auto.sat },
  hl: { get: () => params.hl, set: (v) => { params.hl = v; }, out: (v) => v.toFixed(2), reset: () => auto.hl },
  sh: { get: () => params.sh || 0, set: (v) => { params.sh = v; }, out: (v) => signed(v), reset: () => 0 },
  dn: { get: () => params.dn, set: (v) => { params.dn = v; }, out: (v) => v.toFixed(2), reset: () => auto.dn },
  vig: { get: () => params.vig || 0, set: (v) => { params.vig = v; }, out: (v) => v.toFixed(2), reset: () => 0 },
  sr: { get: () => params.sr || 0, set: (v) => { params.sr = v; }, out: (v) => Math.round(v * 100) + '%', reset: () => 0 },
  shp: { get: () => params.shp || 0, set: (v) => { params.shp = v; }, out: (v) => v.toFixed(2), reset: () => 0 },
  tmp: { get: () => params.tmp || 0, set: (v) => { params.tmp = v; }, out: (v) => signed(v), reset: () => 0 },
  sky: { get: () => params.sky || 0, set: (v) => { params.sky = v; }, out: (v) => signed(v), reset: () => 0 },
};
for (const el of $$('.sl')) {
  const s = sliders[el.dataset.k];
  const input = el.querySelector('input');
  input.addEventListener('input', () => { if (params) { s.set(+input.value); changed(); } });
  input.addEventListener('change', () => commit());
  const reset = () => { if (params) { s.set(s.reset()); changed(true); } };
  el.querySelector('label').addEventListener('dblclick', reset);
  input.addEventListener('dblclick', reset);
}
$('#btnAuto').onclick = resetAuto;
function resetAuto() {
  if (!auto) return;
  const crop = params.crop;
  params = clone(auto);
  if (crop) params.crop = crop;
  rebase();
  changed(true);
  toast('Back to auto.', { label: 'Undo', fn: () => undoRedo(-1) });
}

// ---------- frame (crop) ---------------------------------------------------------------

/** @type {[string, number][]} */
const aspects = [['none', 0], ['1:1', 1], ['4:5', 4 / 5], ['3:2', 3 / 2], ['16:9', 16 / 9], ['phone', 9 / 19.5]];
{
  const box = $('#aspects');
  for (const [name] of aspects) {
    const b = document.createElement('button');
    b.textContent = name;
    b.dataset.a = name;
    b.onclick = () => setAspect(name);
    box.append(b);
  }
}
/** tell the viewer which parts of the canvas the floating UI covers */
function setInset() {
  const bare = $('#app').classList.contains('bare');
  // the panel floats over the image on purpose: the picture runs under it
  // fit the picture into the free area: below the top bar, above the status bar, left of the panel
  const pw = $('#panel')?.getBoundingClientRect().width || 0;
  viewer.inset = phone() ? [0, 48, 0, 0] : bare ? [0, 0, 0, 0] : [16, 64, pw + 8, 48];
}
setInset();

/** frame position on screen (CSS px) for the current aspect, or null */
function frameBox() {
  const a = aspects.find(([n]) => n === aspect)?.[1];
  if (!a) return null;
  const st = $('#stage').getBoundingClientRect();
  const right = !phone() && !$('#app').classList.contains('bare') ? $('#panel').getBoundingClientRect().width : 0;
  const top = phone() ? 56 : 84, L = 32, R = st.width - right - 24, B = st.height - (phone() ? 24 : 64);
  let w = R - L, h = B - top;
  if (w / h > a) w = h * a; else h = w / a;
  return { x: L + (R - L - w) / 2, y: top + (B - top - h) / 2, w, h };
}
/** @param {string} name @param {boolean} [quiet] */
function setAspect(name, quiet) {
  aspect = name;
  $$('#aspects button').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.a === name)));
  if (!params) return;
  if (name === 'none') {
    $('#frame').hidden = true;
    if (params.crop) { delete params.crop; if (!quiet) changed(true); }
    return;
  }
  if (!quiet) coverFrame();
  updateCrop();
  if (!quiet) commit();
}
/** zoom and centre so the image fills the frame (like a photo in a mat) */
function coverFrame() {
  const f = frameBox();
  if (!f || !info) return;
  const d = viewer.dpr;
  viewer.zoom = Math.max((f.w * d) / info.w, (f.h * d) / info.h);
  viewer.fitted = false;
  const cxs = (f.x + f.w / 2) * d, cys = (f.y + f.h / 2) * d;
  viewer.center = [info.w / 2 - (cxs - viewer.canvas.width / 2) / viewer.zoom, info.h / 2 - (cys - viewer.canvas.height / 2) / viewer.zoom];
  viewer.request();
}
function updateCrop() {
  const f = frameBox(), el = $('#frame');
  if (!f || !info) { el.hidden = true; return; }
  el.hidden = false;
  Object.assign(el.style, { left: f.x + 'px', top: f.y + 'px', width: f.w + 'px', height: f.h + 'px' });
  const d = viewer.dpr;
  const [x0, y0] = viewer.toImage(f.x * d, f.y * d), [x1, y1] = viewer.toImage((f.x + f.w) * d, (f.y + f.h) * d);
  params.crop = [x0, y0, x1 - x0, y1 - y0].map((v) => Math.round(v * 10) / 10);
  $('#frameLabel').textContent = `${Math.round(x1 - x0)} × ${Math.round(y1 - y0)} px`;
  if (!comparing && !intro) viewer.setUniforms(toUniforms(params));
}
/** make the stored crop fill the frame on screen */
function fitViewToCrop() {
  const c = params.crop;
  if (!c) return;
  const ratio = c[2] / c[3];
  const best = aspects.slice(1).reduce((a, b) => (Math.abs(Math.log(b[1] / ratio)) < Math.abs(Math.log(a[1] / ratio)) ? b : a));
  aspect = best[0];
  $$('#aspects button').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.a === aspect)));
  const f = frameBox();
  if (!f) return;
  const d = viewer.dpr;
  viewer.zoom = (f.w * d) / c[2];
  viewer.fitted = false;
  const cxs = (f.x + f.w / 2) * d, cys = (f.y + f.h / 2) * d;
  viewer.center = [c[0] + c[2] / 2 - (cxs - viewer.canvas.width / 2) / viewer.zoom, c[1] + c[3] / 2 - (cys - viewer.canvas.height / 2) / viewer.zoom];
  viewer.request();
}

// ---------- compare (hold) ---------------------------------------------------------------

/** @param {boolean} on */
function compare(on) {
  if (!params || on === comparing || intro) return;
  comparing = on;
  $('#compareTag').hidden = !on;
  viewer.setUniforms(toUniforms(on ? { ...clone(auto), crop: params.crop } : params));
}
const cmp = $('#btnCompare');
cmp.addEventListener('pointerdown', () => compare(true));
cmp.addEventListener('pointerup', () => compare(false));
cmp.addEventListener('pointerleave', () => compare(false));

// ---------- geek -------------------------------------------------------------------------

/** @type {{k:string|null, eq:()=>string, note:()=>string}[]} */
const stageEqs = [
  { k: 'bg', eq: () => 'x ← x − (a + b<i>u</i> + c<i>v</i>)', note: () => 'remove the sky gradient (plane fit) · hot pixels are always filled' },
  { k: 'dn', eq: () => `x ← x + (x̄<sub>3×3</sub> − x)·<i>σ</i>(1 − s) &nbsp;<span class="v">σ ${params.dn.toFixed(2)}</span>`, note: () => 'smooth only where the signal s is faint' },
  { k: 'sp', eq: () => `x ← x + (x − x̄<sub>3×3</sub>)·1.5<i>η</i> s &nbsp;<span class="v">η ${(params.shp || 0).toFixed(2)}</span>`, note: () => 'sharpen only where there is signal' },
  { k: 'sr', eq: () => `x ← x<sub>∘</sub> + (1 − <i>ρ</i>)(x − x<sub>∘</sub>) &nbsp;<span class="v">ρ ${(params.sr || 0).toFixed(2)}</span>`, note: () => 'x∘ = grey opening of x: stars removed, nebula kept' },
  { k: null, eq: () => `v<sub>c</sub> = ((x<sub>c</sub> − b<sub>c</sub>)/(w<sub>c</sub> − b<sub>c</sub>) · 2<sup><i>ε</i></sup> − <i>k</i>)/(1 − <i>k</i>) &nbsp;<span class="v">ε ${signed(params.ex)} · k ${(0.03 * (params.sky || 0)).toFixed(3)}</span>`, note: () => 'black and white point, exposure, sky level k = 0.03·sky (always on)' },
  { k: 'co', eq: () => 'rgb = Σ<sub>c</sub> W(h<sub>c</sub>) v<sub>c</sub>', note: () => 'filters → color, white-balanced' },
  { k: 'wm', eq: () => `r ← r(1 + 0.3<i>τ</i>), b ← b(1 − 0.3<i>τ</i>) &nbsp;<span class="v">τ ${signed(params.tmp || 0)}</span>`, note: () => 'warmth' },
  { k: 'st', eq: () => `${curveEq()} &nbsp;<span class="v">β ${fmt(params.soft)}</span>`, note: () => (params.pc ? 'stretch intensity I = ⅓Σrgb, keep color ratios' : 'stretch each of r, g, b') },
  { k: 'sa', eq: () => `rgb ← L + <i>χ</i>(rgb − L) &nbsp;<span class="v">χ ${params.sat.toFixed(2)}</span>`, note: () => 'chroma around luminance' },
  { k: 'sh', eq: () => `y ← y + <i>γ</i>·0.9·y(1−y)² &nbsp;<span class="v">γ ${signed(params.sh || 0)}</span>`, note: () => 'shadows' },
  { k: 'hl', eq: () => `m ← k + (1−k) tanh((m−k)/(1−k)) &nbsp;<span class="v">κ ${params.hl.toFixed(2)}</span>`, note: () => 'highlight knee, k = 1 − 0.7κ' },
  { k: 'vg', eq: () => `rgb ← rgb · (1 − <i>ν</i> S(r)) &nbsp;<span class="v">ν ${(params.vig || 0).toFixed(2)}</span>`, note: () => 'vignette around the frame' },
];
function curveEq() {
  switch (params.st) {
    case 'asinh': return 'y = asinh(I/<i>β</i>) / asinh(1/<i>β</i>)';
    case 'log': return 'y = ln(1 + I/<i>β</i>) / ln(1 + 1/<i>β</i>)';
    case 'sqrt': return 'y = √I';
    default: return 'y = I';
  }
}
/** @type {[string, string, string, number, number, number][]} */
const geekNums = [['ε', 'ex', 'exposure (stops)', -6, 6, 0.05], ['β', 'soft', 'softening', 1e-6, 100, 0.001], ['χ', 'sat', 'chroma', 0, 4, 0.05], ['γ', 'sh', 'shadows', -1, 1, 0.05],
  ['κ', 'hl', 'highlight knee', 0, 1, 0.05], ['σ', 'dn', 'denoise', 0, 1, 0.05], ['ν', 'vig', 'vignette', 0, 1, 0.05],
  ['ρ', 'sr', 'star removal', 0, 1, 0.05], ['η', 'shp', 'sharpen', 0, 1, 0.05], ['τ', 'tmp', 'warmth', -1, 1, 0.05], ['k', 'sky', 'sky level', -1, 1, 0.05]];
{
  const box = $('#gNums');
  for (const [sym, k, title, lo, hi, step] of geekNums) {
    const l = document.createElement('label');
    l.textContent = sym;
    l.title = title;
    const inp = document.createElement('input');
    inp.type = 'number';
    inp.step = String(step);
    inp.dataset.k = k;
    inp.setAttribute('aria-label', title);
    inp.onchange = () => { const v = +inp.value; if (isFinite(v)) params[k] = Math.min(Math.max(v, lo), hi); changed(true); };
    box.append(l, inp);
  }
}
$('#gStretch').onchange = () => { params.st = $('#gStretch').value; changed(true); };
$('#gPreserve').onchange = () => { params.pc = $('#gPreserve').checked; changed(true); };

function buildGeek() {
  const eqs = $('#eqs');
  eqs.textContent = '';
  stageEqs.forEach((s, n) => {
    const li = document.createElement('li');
    li.dataset.n = String(n);
    if (s.k) {
      li.tabIndex = 0;
      li.title = 'click to switch this stage off or on';
      const toggle = (/** @type {Event} */ e) => {
        if (e instanceof KeyboardEvent && e.key !== 'Enter' && e.key !== ' ') return;
        e.preventDefault();
        params.stg[/** @type {string} */ (s.k)] = !params.stg[/** @type {string} */ (s.k)];
        changed(true);
      };
      li.onclick = toggle;
      li.onkeydown = toggle;
    } else li.className = 'fixed';
    eqs.append(li);
  });
  const box = $('#chans');
  box.textContent = '';
  info.channels.forEach((/** @type {any} */ ch, /** @type {number} */ i) => {
    const d = document.createElement('div');
    d.className = 'chan';
    d.dataset.i = String(i);
    d.innerHTML = `<div class="head"><span class="dot" title="click: on/off"></span><span class="name">${ch.filter}</span>
      <span class="lam">${ch.wavelengthUm ? '<i>λ</i> ' + ch.wavelengthUm.toFixed(3) + ' µm' : ''}</span></div>
      <canvas class="hist" width="520" height="68" aria-label="Histogram of ${ch.filter}: drag to set black and white"></canvas>
      <div class="bw"><i>b</i><input type="number" class="b" step="any" aria-label="black"><i>w</i><input type="number" class="w" step="any" aria-label="white"></div>`;
    const q = (/** @type {string} */ s) => /** @type {any} */ (d.querySelector(s));
    q('.dot').onclick = () => { params.ch[i].on = !params.ch[i].on; changed(true); };
    q('.b').onchange = () => { params.ch[i].b = +q('.b').value; changed(true); };
    q('.w').onchange = () => { params.ch[i].w = +q('.w').value; changed(true); };
    histDrag(q('.hist'), i);
    box.append(d);
  });
  /** @type {[string,string][]} */
  const kv = [
    ['size', `${info.w} × ${info.h} px`],
    ['filters', info.channels.map((/** @type {any} */ c) => c.filter).join(' ')],
    ['unit', info.channels[0]?.unit || '—'],
    ['tiles', `${info.levels.length} levels · ${info.tileSize}² · ${viewer.q8 ? '8-bit asinh' : 'float16'}`],
  ];
  if (info.wcs) {
    const cd = info.wcs.cd;
    kv.push(['scale', (Math.sqrt(Math.abs(cd[0][0] * cd[1][1] - cd[0][1] * cd[1][0])) * 3600).toFixed(3) + '″ / px']);
  }
  kv.push(['server', `fetch ${info.timing.fetch.toFixed(0)} · prep ${info.timing.prepare.toFixed(0)} · tiles ${info.timing.pyramid.toFixed(0)} ms`]);
  for (const n of info.notes) kv.push(['note', n]);
  $('#frameInfo').innerHTML = kv.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join('');
}

// histogram axis is asinh-scaled (mirror of pipeline.Histogram.HistX)
/** @param {any} h @param {number} v */
const histX = (h, v) => Math.asinh((v - h.lo) / h.k) / Math.asinh((h.hi - h.lo) / h.k);
/** @param {any} h @param {number} x */
const histV = (h, x) => h.lo + h.k * Math.sinh(x * Math.asinh((h.hi - h.lo) / h.k));

/** @param {HTMLCanvasElement} cv @param {number} i */
function histDrag(cv, i) {
  /** @type {'b'|'w'|null} */ let which = null;
  const val = (/** @type {PointerEvent} */ e) => {
    const r = cv.getBoundingClientRect();
    return histV(info.stats[i].hist, Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1));
  };
  /** @param {PointerEvent} e */
  const move = (e) => {
    if (!which) return;
    const c = params.ch[i], v = val(e);
    if (which === 'b') c.b = Math.min(v, c.w - 1e-9); else c.w = Math.max(v, c.b + 1e-9);
    changed();
  };
  cv.onpointerdown = (e) => {
    const v = val(e), c = params.ch[i];
    which = Math.abs(v - c.b) < Math.abs(v - c.w) ? 'b' : 'w';
    cv.setPointerCapture(e.pointerId);
    move(e);
  };
  cv.onpointermove = move;
  cv.onpointerup = () => { which = null; commit(); };
}

/** @param {HTMLCanvasElement} cv @param {number} i */
function drawHist(cv, i) {
  const g = /** @type {CanvasRenderingContext2D} */ (cv.getContext('2d'));
  const h = info.stats[i].hist, W = cv.width, H = cv.height, c = params.ch[i];
  g.clearRect(0, 0, W, H);
  if (!h.counts.length) return;
  const max = Math.log1p(Math.max(...h.counts));
  const rgb = hueRGB(params.stg.co ? c.h : -1).map((v) => Math.round(110 + v * 145));
  g.beginPath();
  g.moveTo(0, H);
  h.counts.forEach((/** @type {number} */ n, /** @type {number} */ k) => g.lineTo((k / (h.counts.length - 1)) * W, H - (Math.log1p(n) / max) * (H - 6)));
  g.lineTo(W, H);
  g.fillStyle = `rgba(${rgb.join(',')},0.16)`;
  g.fill();
  g.strokeStyle = `rgba(${rgb.join(',')},0.9)`;
  g.lineWidth = 1.5;
  g.stroke();
  g.fillStyle = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim() || '#e3b45a';
  for (const v of [c.b, c.w]) g.fillRect(Math.round(Math.min(Math.max(histX(h, v), 0), 1) * (W - 2)), 0, 2, H);
}

function drawCurve() {
  const svg = $('#curve');
  const b = Math.max(params.soft, 1e-6);
  const f = (/** @type {number} */ x) => {
    if (!params.stg.st) return x;
    switch (params.st) {
      case 'asinh': return Math.asinh(x / b) / Math.asinh(1 / b);
      case 'log': return Math.log1p(x / b) / Math.log1p(1 / b);
      case 'sqrt': return Math.sqrt(x);
      default: return x;
    }
  };
  let d = '';
  for (let k = 0; k <= 120; k++) {
    const x = (k / 120) ** 2; // denser near 0, where the action is
    d += `${k ? 'L' : 'M'}${(x * 100).toFixed(2)},${(60 - Math.min(f(x * 2 ** params.ex), 1) * 60).toFixed(2)}`;
  }
  let grid = '';
  for (let k = 1; k < 4; k++) grid += `<line class="grid" x1="${k * 25}" y1="0" x2="${k * 25}" y2="60"/><line class="grid" x1="0" y1="${k * 15}" x2="100" y2="${k * 15}"/>`;
  svg.innerHTML = `${grid}<path class="id" d="M0,60 L100,0"/><path class="f" d="${d}"/>`;
}

// ---------- sync everything to params ---------------------------------------------------

function syncControls() {
  if (!params) return;
  syncPad();
  syncRibbon();
  for (const el of $$('.sl')) {
    const s = sliders[el.dataset.k], input = el.querySelector('input'), v = s.get();
    if (document.activeElement !== input) input.value = String(v);
    el.querySelector('output').textContent = s.out(v);
  }
  $$('#moods button').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.mood === params.mood)));
  if (mode !== 'geek') return;
  $$('#eqs li').forEach((li) => {
    const s = stageEqs[+li.dataset.n];
    li.innerHTML = `<span>${s.eq()}<small>${s.note()}</small></span>`;
    li.classList.toggle('off', !!s.k && !params.stg[s.k]);
  });
  $$('.chan').forEach((d) => {
    const i = +d.dataset.i, c = params.ch[i];
    d.classList.toggle('off', !c.on);
    for (const [cls, v] of [['.b', c.b], ['.w', c.w]]) {
      const el = d.querySelector(cls);
      if (document.activeElement !== el) el.value = String(+(+v).toPrecision(5));
    }
    d.querySelector('.dot').style.background = cssHue(params.stg.co ? c.h : -1);
    drawHist(d.querySelector('.hist'), i);
  });
  $('#gStretch').value = params.st;
  $('#gPreserve').checked = params.pc;
  for (const inp of $$('#gNums input')) if (document.activeElement !== inp) inp.value = String(+(+(params[inp.dataset.k] || 0)).toPrecision(4));
  drawCurve();
}

/** @param {string} m */
function setMode(m) {
  mode = m;
  localStorage.setItem('mode', m);
  $$('.modes button').forEach((b) => b.setAttribute('aria-selected', String(b.dataset.mode === m)));
  $('#guided').hidden = m !== 'guided';
  $('#geek').hidden = m !== 'geek';
  caption(null);
  syncControls();
  viewer.onView();
}
$$('.modes button').forEach((b) => (b.onclick = () => setMode(b.dataset.mode)));

// ---------- loading -----------------------------------------------------------------------

/** @type {EventSource|null} */ let es = null;
/** @param {string} dataset @param {string} region @param {any} [recipe] */
function load(dataset, region, recipe, retry = 0) {
  closeSheets();
  if (es) es.close();
  $('#empty').hidden = true;
  if (!intro) $('#loader').hidden = false;
  $('#loaderStage').textContent = retry ? 'Reconnecting' : 'Connecting';
  if (!retry) { $('#loaderBar').style.width = '0%'; $('#loaderNum').textContent = '0'; }
  es = new EventSource(`/api/load?dataset=${encodeURIComponent(dataset)}&region=${encodeURIComponent(region)}`);
  es.addEventListener('progress', (e) => {
    const p = JSON.parse(/** @type {MessageEvent} */ (e).data);
    $('#loaderStage').textContent = p.stage || 'working';
    $('#loaderHint').hidden = !/download|asking MAST/.test(p.stage || '');
    $('#loaderBar').style.width = (p.frac * 100).toFixed(1) + '%';
    $('#loaderNum').textContent = String(Math.round(p.frac * 100));
    intro?.progress(p.frac, p.stage);
  });
  es.addEventListener('ready', (e) => {
    es?.close();
    es = null;
    $('#loaderHint').hidden = true;
    delete regionCache[dataset]; // it is on the server now
    ready(JSON.parse(/** @type {MessageEvent} */ (e).data), recipe);
  });
  const fail = (/** @type {string} */ msg) => {
    es?.close();
    es = null;
    $('#loader').hidden = true;
    intro?.abort();
    if (!info) { $('#empty').hidden = false; if ($('#picker').hidden) openPicker(); }
    toast(msg);
  };
  es.addEventListener('fail', (e) => fail('Could not load: ' + JSON.parse(/** @type {MessageEvent} */ (e).data).error));
  // a long first download can outlive a proxy's stream: the job keeps running
  // on the server, so reconnect and pick it up again
  es.onerror = () => {
    if (!es) return;
    if (retry < 20) { es.close(); es = null; setTimeout(() => load(dataset, region, recipe, retry + 1), 1500); return; }
    fail('Lost the connection to the server while loading.');
  };
}

/**
 * The server keeps only so many frames in memory (and forgets them all on a
 * restart). When it has let ours go, open it again quietly, without touching
 * the view or the recipe, and carry on. One at a time; resolves true when back.
 * @type {Promise<boolean>|null}
 */
let reopening = null;
function reopen() {
  if (reopening) return reopening;
  const fi = info;
  if (!fi) return Promise.resolve(false);
  const slow = setTimeout(() => toast(fi.deepening ? 'Loading the deeper picture…' : 'Reopening this picture on the server…'), 1200);
  reopening = new Promise((resolve) => {
    let tries = 0;
    const go = () => {
      const src = new EventSource(`/api/load?dataset=${encodeURIComponent(fi.dataset.id)}&region=${encodeURIComponent(fi.region.id)}`);
      const done = (/** @type {boolean} */ ok, /** @type {any} */ nfi) => {
        src.close();
        clearTimeout(slow);
        reopening = null;
        if (ok && info === fi && fi.deepening) deepened(nfi);
        else if (ok && info === fi) { info.epoch = nfi.epoch; viewer.resume(nfi); }
        else if (!ok) toast('Lost this picture on the server. Open it again from the sky map.');
        resolve(ok);
      };
      src.addEventListener('ready', (e) => done(true, JSON.parse(/** @type {MessageEvent} */ (e).data)));
      src.addEventListener('fail', () => done(false, null));
      src.onerror = () => { src.close(); if (++tries < 10) setTimeout(go, 1500); else done(false, null); };
    };
    go();
  });
  return reopening;
}
let reopenedAt = 0, reopenRun = 0;
viewer.onGone = () => {
  // reopened just now and gone again at once: something else is wrong, stop
  reopenRun = performance.now() - reopenedAt < 20000 ? reopenRun + 1 : 0;
  if (reopenRun >= 3) { toast('The server keeps losing this picture. Reload the page to try again.'); return; }
  reopen().then((ok) => { if (ok) reopenedAt = performance.now(); });
};

/**
 * More visits of this picture are being stacked on the server. When they are
 * ready the server lets the single-visit frame go: check now and then (only
 * while the tab is visible), reopen it, and swap the deeper pixels in under
 * the same view and recipe.
 */
let deepenTimer = 0;
function watchDeepening() {
  clearInterval(deepenTimer);
  if (!info?.deepening) return;
  const fi = info;
  deepenTimer = setInterval(async () => {
    if (info !== fi || !fi.deepening) { clearInterval(deepenTimer); return; }
    if (document.visibilityState !== 'visible' || reopening) return;
    const r = await fetch(`/api/pixel/${encodeURIComponent(fi.key)}?x=0&y=0`).catch(() => null);
    if (r && r.status === 410 && info === fi) reopen();
  }, 20000);
}
/** @param {any} nfi */
function deepened(nfi) {
  clearInterval(deepenTimer);
  // a growing whole program moves its origin: keep the view and crop on the same sky
  const dx = nfi.wcs && info.wcs ? Math.round(nfi.wcs.crpix[0] - info.wcs.crpix[0]) : 0;
  const dy = nfi.wcs && info.wcs ? Math.round(nfi.wcs.crpix[1] - info.wcs.crpix[1]) : 0;
  Object.assign(info, nfi);
  if (dx || dy) {
    viewer.center = [viewer.center[0] + dx, viewer.center[1] + dy];
    if (params.crop) params.crop = [params.crop[0] + dx, params.crop[1] + dy, params.crop[2], params.crop[3]];
  }
  viewer.replace(info);
  buildGeek();
  viewer.setUniforms(toUniforms(params));
  toast(info.region.whole ? `More of the program is in: ${info.region.name.replace('Whole program · ', '')}.` : 'Deeper picture: more visits are stacked now, so there is less noise.');
  watchDeepening(); // a whole program keeps filling in
}

/** fetch against the open frame: if the server has let it go (410), reopen it and try once more. @param {() => string} url @param {RequestInit} [opt] */
async function frameFetch(url, opt) {
  let r = await fetch(url(), opt).catch(() => null);
  if (r && r.status === 410 && await reopen()) r = await fetch(url(), opt).catch(() => null);
  return r;
}

/** @param {any} fi @param {any} recipe */
function ready(fi, recipe) {
  info = fi;
  applyBrand(fi.dataset?.telescope || undefined);
  auto = fi.auto;
  params = clone(auto);
  params.sh = params.sh || 0;
  params.vig = params.vig || 0;
  if (recipe && recipe.ch?.length === fi.channels.length) params = { ...params, ...recipe, stg: { ...auto.stg, ...(recipe.stg || {}) } };
  else if (recipe) toast('That recipe was made for different filters; using auto settings.');
  rebase();
  undo = [];
  redo = [];
  lastCommitted = '';
  $('#btnUndo').hidden = true;
  localStorage.setItem('last', JSON.stringify({ d: fi.dataset.id, g: fi.region.id }));
  $('#loader').hidden = true;
  $('#title').textContent = `${fi.dataset.title} · ${fi.region.name}`;
  $('#viewTitle').textContent = `${fi.dataset.title} · ${fi.region.name}`;
  $('#viewCredit').textContent = fi.dataset.synthetic ? (fi.dataset.label || 'Synthetic data, not a real observation') : fi.dataset.credit;
  $('#synth').hidden = !fi.dataset.synthetic;
  $('#synth').textContent = fi.dataset.kind === 'simulation' ? 'Simulated' : 'Synthetic'; $('#synth').title = fi.dataset.label || 'Synthetic data, not a real observation';
  $('#app').classList.toggle('synthetic', !!fi.dataset.synthetic);
  $('#credit').textContent = fi.dataset.credit;
  setInset();
  viewer.setFrame(fi);
  buildRibbon();
  buildMoods();
  buildGeek();
  if (params.crop) fitViewToCrop();
  else setAspect('none', true);
  commit();
  syncControls();
  watchDeepening();
  if (intro) intro.ready(fi, params, toUniforms);
  else develop(params);
}

/**
 * Developing: tween from a dark, flat, grey rendering to the recipe, like a
 * print appearing in the tray. 1.6 s; skipped for reduced motion.
 * @param {any} target
 */
function develop(target) {
  if (reduceMotion) { viewer.setUniforms(toUniforms(target)); return; }
  const from = { ...clone(target), ex: target.ex - 3.5, soft: Math.max(1, target.soft), sat: 0, hl: 0, dn: 0 };
  const t0 = performance.now(), dur = 1600;
  const step = () => {
    if (params !== target || comparing) return; // the user took over
    const t = Math.min((performance.now() - t0) / dur, 1), e = 1 - (1 - t) ** 3;
    /** @type {any} */ const p = clone(target);
    for (const k of ['ex', 'sat', 'hl', 'dn']) p[k] = from[k] + (target[k] - from[k]) * e;
    p.soft = Math.exp(Math.log(from.soft) + (Math.log(target.soft) - Math.log(from.soft)) * e);
    viewer.setUniforms(toUniforms(p));
    if (t < 1) requestAnimationFrame(step);
  };
  step();
}

// ---------- picker ---------------------------------------------------------------------------

/** @type {any[]} */ let datasets = [];
/** @type {string|null} */ let selRegion = null;

/** @type {Record<string, any[]>} */ const regionCache = {};
/** @param {string} id */
async function regionsOf(id) {
  if (regionCache[id]) return regionCache[id];
  const r = await fetch(`/api/datasets/${encodeURIComponent(id)}/regions`);
  if (!r.ok) throw new Error(await r.text());
  return (regionCache[id] = (await r.json()) || []);
}
/** @type {any} */ let pickDs = null;
const sky = new SkyMap($('#skyMap'), {
  onDataset: (id) => { const d = datasets.find((x) => x.id === id); if (d) selectDataset(d); },
  onRegion: (id, add) => { selRegion = add ? joinRegion(selRegion, id) : id; redrawDetail(); },
  onOpen: (id) => { if (pickDs) load(pickDs.id, id); },
  onWhole: () => showWholeSky(),
});
/** The whole sky, with the list's dataset marked; the detail says what to do. */
function showWholeSky() {
  sky.current = pickDs?.id || null;
  sky.show(null);
  $$('#dsList button').forEach((b) => b.setAttribute('aria-current', String(b.dataset.id === pickDs?.id)));
  if (!pickDs) $('#dsDetail').innerHTML = '<h3>Where should we look?</h3><p>Each ring on the map is a place Roman has photographed. Click one, or a name in the list, to see its patches of sky.</p>';
}
let redrawDetail = () => {};
const MAX_JOIN = 9; // core/source.MaxCells
/** @param {string} t */
const esc = (t) => String(t).replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

/** The 3 × 3 block of sky cells centred on a single selected cell ("…x57y60"), or ''. @param {string|null} sel @param {any[]} parts */
function grid3(sel, parts) {
  const m = /^(.*x)(\d+)y(\d+)$/.exec(String(sel || ''));
  if (!m || String(sel).includes('+')) return '';
  const have = new Set(parts.map((r) => r.id));
  const ids = [];
  for (let dy = -1; dy <= 1; dy++) for (let dx = -1; dx <= 1; dx++) {
    const id = `${m[1]}${String(+m[2] + dx).padStart(m[2].length, '0')}y${String(+m[3] + dy).padStart(m[3].length, '0')}`;
    if (have.has(id)) ids.push(id);
  }
  return ids.length > 1 ? ids.join('+') : '';
}

/** What waiting to expect for the chosen regions. @param {any[]} rs */
function waitNote(rs) {
  if (!rs.length) return '';
  const todo = rs.filter((r) => !r.ready);
  if (!todo.length) return 'Already on the server: opens in a few seconds.';
  const mb = todo.reduce((a, r) => a + (r.bytes || 0), 0) / 1e6;
  const min = Math.max(1, Math.round(todo.length * 1.2));
  return `${todo.length === rs.length ? 'First time anyone opens ' + (rs.length > 1 ? 'these' : 'this') : todo.length + ' of these need'} downloading from NASA's archive: about ${mb > 900 ? (mb / 1000).toFixed(1) + ' GB' : Math.round(mb) + ' MB'}, roughly ${min} minute${min === 1 ? '' : 's'}. After that it's instant for everyone.`;
}

/** Add or remove a region from a joined selection ("a+b"). @param {string|undefined} sel @param {string} id */
function joinRegion(sel, id) {
  const ids = (sel && sel !== 'mosaic' && !sel.startsWith('all-') ? sel.split('+') : []).filter(Boolean);
  const i = ids.indexOf(id);
  if (i >= 0) { if (ids.length > 1) ids.splice(i, 1); }
  else if (ids.length >= MAX_JOIN) toast(`Up to ${MAX_JOIN} regions can be joined.`);
  else ids.push(id);
  return ids.join('+');
}

/** @param {{whole?: boolean}} [opt] whole: start on the whole-sky map */
async function openPicker(opt = {}) {
  $('#picker').hidden = false;
  $('#keys').hidden = true;
  try { datasets = (await (await fetch('/api/datasets')).json()) || []; } catch { toast('Server not reachable.'); return; }
  const withRegions = await Promise.all(datasets.map(async (d) => ({ ...d, regions: await regionsOf(d.id).catch(() => []) })));
  sky.setDatasets(withRegions);
  const list = $('#dsList');
  list.textContent = '';
  if (!datasets.length) list.innerHTML = '<li class="dim">No datasets. Put files in data/images or data/asdf.</li>';
  for (const d of datasets) {
    const li = document.createElement('li');
    const b = document.createElement('button');
    const kind = d.kind === 'roman' ? 'Roman' : d.kind === 'simulation' ? 'simulated' : d.synthetic ? 'synthetic' : d.kind === 'image' ? 'press image' : 'asdf';
    b.innerHTML = `<span class="date">${d.date || '—'}</span><span class="kind ${d.synthetic ? 'synthetic' : ''}">${kind}</span><span class="t">${d.title}</span>`;
    b.onclick = () => selectDataset(d);
    b.onpointerenter = b.onfocus = () => sky.hint(d.id);
    b.onpointerleave = b.onblur = () => sky.hint(null);
    b.dataset.id = d.id;
    li.append(b);
    list.append(li);
  }
  const cur = info ? datasets.find((d) => d.id === info.dataset.id) : null;
  if (cur && !opt.whole) await selectDataset(cur, info?.region.id);
  else { pickDs = cur || null; showWholeSky(); }
  /** @type {any} */ (list.querySelector('[aria-current="true"]') || list.querySelector('button'))?.focus();
}

/** @param {any} d @param {string} [region] */
async function selectDataset(d, region) {
  $$('#dsList button').forEach((b) => b.setAttribute('aria-current', String(b.dataset.id === d.id)));
  pickDs = d;
  const box = $('#dsDetail');
  box.innerHTML = `<h3>${d.title}</h3><p>${d.description || ''}</p><p class="dim">…</p>`;
  let regions = [];
  try {
    regions = await regionsOf(d.id);
  } catch (e) {
    box.querySelector('.dim').textContent = 'Could not list regions: ' + /** @type {Error} */ (e).message;
    return;
  }
  // a whole-program picture is listed apart from its cells, and opens first
  const whole = regions.find((/** @type {any} */ r) => r.whole);
  regions = regions.filter((/** @type {any} */ r) => !r.whole);
  selRegion = region && (region === whole?.id || region.split('+').every((id) => regions.some((/** @type {any} */ r) => r.id === id))) ? region : whole?.id || (regions.find((/** @type {any} */ r) => r.ready) || regions[0])?.id;
  const onSky = regions.some((/** @type {any} */ r) => r.sky?.length);
  sky.show(onSky ? d.id : null, selRegion);
  if (onSky) fetch(`/api/sky/${encodeURIComponent(d.id)}`).then((r) => r.json()).then((j) => { if (pickDs === d) sky.setCells(j.regions); }).catch(() => {});
  const draw = () => {
    const W = 300, H = 300 * Math.max(0.2, Math.min(1.2, regions[0] ? regions[0].height / regions[0].width : 1));
    const chosen = new Set(String(selRegion).split('+'));
    const parts = regions.filter((/** @type {any} */ r) => r.id !== 'mosaic');
    const many = parts.length > 24; // a grid of blocks: no labels, list only the chosen one
    const rects = parts.map((/** @type {any} */ r) =>
      `<rect data-id="${r.id}" class="${chosen.has(r.id) || selRegion === 'mosaic' ? 'sel' : ''}" x="${r.box[0] * W}" y="${r.box[1] * H}" width="${r.box[2] * W}" height="${r.box[3] * H}"><title>${r.name}</title></rect>
       ${many ? '' : `<text x="${(r.box[0] + r.box[2] / 2) * W}" y="${(r.box[1] + r.box[3] / 2) * H + 3}" text-anchor="middle">${r.id.replace('WFI', '')}</text>`}`).join('');
    const listed = many ? regions.filter((/** @type {any} */ r) => chosen.has(r.id)) : regions;
    const isWhole = !!whole && selRegion === whole.id;
    const n = isWhole ? 1 : chosen.size;
    box.innerHTML = `<h3>${d.title}</h3><p>${d.description || ''}</p>
      ${parts.length > 1 && !onSky ? `<svg class="foot-map" viewBox="-2 -2 ${W + 4} ${H + 4}" aria-label="Detector footprint">${rects}</svg>` : ''}
      ${many && !onSky ? '<p class="dim">north up, east left · click a block</p>' : ''}
      ${whole ? `<ol class="regions whole"><li data-whole="1" class="${isWhole ? 'sel' : ''}" tabindex="0">
        <span>${esc(whole.name)} <span class="num">${whole.filters.join(' ')}</span></span><span class="num"><span class="ready">ready</span></span></li></ol>
        <p class="dim">Every cell of the program, shrunk and joined into one picture. Export can download any part of it at full resolution.</p>` : ''}
      <ol class="regions">${listed.map((/** @type {any} */ r) => `<li data-id="${r.id}" class="${chosen.has(r.id) ? 'sel' : ''}" tabindex="0">
        <span>${esc(r.name)} <span class="num">${r.filters.join(' ')}</span></span>
        <span class="num">${r.ready ? '<span class="ready">ready</span>' : r.width ? `${r.width}×${r.height} · ${bytes(r.bytes)}` : r.bytes ? bytes(r.bytes) : ''}</span></li>`).join('')}</ol>
      ${n > 1 ? `<p class="dim">${n} regions, joined into one picture${n > 4 ? ' at lower resolution' : ''}. Shift-click a region to add or drop it.</p>` : onSky && parts.length > 1 ? '<p class="dim">Shift-click to join up to 9 regions into one wider picture.</p>' : ''}
      ${grid3(selRegion, parts) ? `<p><button class="text" id="btnWide">Select the 3 × 3 block around it</button></p>` : ''}
      <button class="pill go" id="btnDevelop">${isWhole ? 'Develop the whole program' : n > 1 ? `Develop ${n} regions joined` : 'Develop'}</button>
      <p class="dim wait">${isWhole ? 'Built on the server ahead of time: opens in a few seconds.' : waitNote(listed.filter((/** @type {any} */ r) => chosen.has(r.id)))}</p>
      <p class="dim" style="margin-top:24px">${d.credit}</p>`;
    box.querySelectorAll('[data-id]').forEach((/** @type {any} */ el) => {
      el.onclick = (/** @type {MouseEvent} */ e) => { selRegion = e.shiftKey || e.metaKey || e.ctrlKey ? joinRegion(selRegion, el.dataset.id) : el.dataset.id; draw(); };
      el.onkeydown = (/** @type {KeyboardEvent} */ e) => { if (e.key === 'Enter') load(d.id, el.dataset.id); };
    });
    const wl = box.querySelector('[data-whole]');
    if (wl && whole) {
      /** @type {HTMLElement} */ (wl).onclick = () => { selRegion = whole.id; draw(); };
      /** @type {HTMLElement} */ (wl).onkeydown = (/** @type {KeyboardEvent} */ e) => { if (e.key === 'Enter') load(d.id, whole.id); };
    }
    box.querySelector('#btnDevelop').onclick = () => load(d.id, /** @type {string} */ (selRegion));
    const wide = box.querySelector('#btnWide');
    if (wide) wide.onclick = () => { selRegion = grid3(selRegion, parts); draw(); };
    sky.select(/** @type {string} */ (selRegion));
  };
  redrawDetail = draw;
  draw();
}

function closeSheets() { $('#exportSheet').hidden = true; $('#picker').hidden = true; $('#keys').hidden = true; $('#postSheet').hidden = true; }
$('#btnData').onclick = () => ($('#picker').hidden ? openPicker() : closeSheets());
$$('[data-open-picker]').forEach((b) => (b.onclick = () => openPicker({ whole: true })));
$$('[data-close]').forEach((b) => (b.onclick = closeSheets));
$('#btnKeys').onclick = () => { $('#keys').hidden = !$('#keys').hidden; $('#picker').hidden = true; };
$('#btnReplay').onclick = () => { closeSheets(); if (info) startIntro(true); };

// ---------- export & share ----------------------------------------------------------------------

/** @param {Blob} blob @param {string} name */
function download(blob, name) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
}

/** @type {string|null|undefined} */ let myHandle;
async function handle() {
  if (myHandle === undefined) myHandle = (await fetch('/api/me').then((r) => r.json()).catch(() => ({}))).user?.handle || null;
  return myHandle;
}
/** A small server render of the current frame, as pixels. @returns {Promise<ImageData|null>} */
async function thumbPixels() {
  const r = await frameFetch(() => `/api/export/${encodeURIComponent(info.key)}?bits=8&max=360`, { method: 'POST', body: JSON.stringify(params) });
  if (!r || !r.ok) return null;
  const bmp = await createImageBitmap(await r.blob()), c = new OffscreenCanvas(bmp.width, bmp.height), g = /** @type {any} */ (c.getContext('2d'));
  g.drawImage(bmp, 0, 0);
  return g.getImageData(0, 0, bmp.width, bmp.height);
}
/** Everything the gold edge carries: the recipe as a code, the name, the color trace, the scale. @param {ImageData|null} thumb @returns {Promise<Plate.PlateData>} */
async function plateData(thumb) {
  const by = await handle();
  const hues = params.ch.map((/** @type {any} */ c) => (c.on === false ? -1 : params.stg.co ? c.h : -1));
  const code = await Plate.pack({ v: 1, pipe: 'roman/1', d: info.dataset.id, g: info.region.id, p: params, by: by || undefined, at: new Date().toISOString() });
  let arcminPx = 0;
  if (info.wcs) { const cd = info.wcs.cd; arcminPx = 1 / (Math.sqrt(Math.abs(cd[0][0] * cd[1][1] - cd[0][1] * cd[1][0])) * 60); }
  return { code, name: by || '', hues, trace: thumb ? Plate.trace(thumb, hues, hueRGB) : [], arcminPx };
}

let plateStyle = localStorage.getItem('plate') === 'none' ? 'none' : 'edge';
async function openExport() {
  if (!info) return;
  closeSheets();
  $('#exportSheet').hidden = false;
  const [, , w, h] = frameRect(params).map(Math.round);
  $('#exGo').textContent = `Download ${w} × ${h}`;
  showFullRes(w, h);
  const box = $('#plates');
  box.textContent = '';
  /** @type {HTMLCanvasElement[]} */ const cvs = [];
  for (const st of Plate.STYLES) {
    const b = document.createElement('button');
    b.setAttribute('role', 'radio');
    b.dataset.s = st.id;
    const cv = document.createElement('canvas');
    cvs.push(cv);
    b.append(cv);
    b.insertAdjacentHTML('beforeend', `<span>${st.name}</span><small>${st.note}</small>`);
    b.onclick = () => { plateStyle = st.id; localStorage.setItem('plate', st.id); markPlate(); };
    b.ondblclick = () => doExport();
    box.append(b);
  }
  markPlate();
  const thumb = await thumbPixels();
  const d = await plateData(thumb);
  Plate.STYLES.forEach((st, i) => {
    const L = Plate.layout(st.id, w, h, d), k = Math.min(360 / L.W, 220 / L.H), cv = cvs[i];
    cv.width = Math.round(L.W * k);
    cv.height = Math.round(L.H * k);
    const g = /** @type {CanvasRenderingContext2D} */ (cv.getContext('2d'));
    g.scale(k, k);
    g.imageSmoothingEnabled = false;
    Plate.draw(g, st.id, L, w, h, d);
    if (thumb) { const t = new OffscreenCanvas(thumb.width, thumb.height); /** @type {any} */ (t.getContext('2d')).putImageData(thumb, 0, 0); g.drawImage(t, 0, 0, w, h); }
  });
}
function markPlate() { $$('#plates button').forEach((b) => b.setAttribute('aria-checked', String(b.dataset.s === plateStyle))); }

async function doExport(bits = 16) {
  if (!info) return;
  const [, , w, h] = frameRect(params).map(Math.round);
  const style = plateStyle;
  closeSheets();
  toast(`Rendering ${w} × ${h} at ${bits}-bit…`);
  const t0 = performance.now();
  let url = `/api/export/${encodeURIComponent(info.key)}?bits=${bits}`, body = JSON.stringify(params);
  if (style !== 'none') try {
    const d = await plateData(await thumbPixels());
    const L = Plate.layout(style, w, h, d);
    const cv = new OffscreenCanvas(L.W, L.H);
    const g = /** @type {any} */ (cv.getContext('2d'));
    if (!g) { toast('This browser cannot draw a plate that large; try image only.'); return; }
    Plate.draw(g, style, L, w, h, d);
    const png = await cv.convertToBlob({ type: 'image/png' });
    const b64 = await new Promise((res) => { const fr = new FileReader(); fr.onload = () => res(String(fr.result).split(',')[1]); fr.readAsDataURL(png); });
    url += '&plate=1';
    body = `{"params":${body},"plate":"${b64}","x":0,"y":0,"style":"${style}"}`;
  } catch {
    toast('This browser could not draw a plate that large. Try "Image only".');
    return;
  }
  const r = await frameFetch(() => url, { method: 'POST', body, headers: { 'Content-Type': 'application/json' } });
  if (!r || !r.ok) { toast('Export failed: ' + (r ? await r.text() : 'no connection')); return; }
  const blob = await r.blob();
  let name = (r.headers.get('Content-Disposition') || '').match(/filename="([^"]+)"/)?.[1] || 'roman.png';
  if (style !== 'none') name = name.replace('.png', `_${style}.png`);
  download(blob, name);
  toast(`Saved ${name} · ${bytes(blob.size)} · ${((performance.now() - t0) / 1000).toFixed(1)} s`);
}

// ---------- full resolution, rendered in the browser -------------------------------------
// A shrunk picture (a whole program, joined cells) can be exported at full
// resolution: the server answers with a plan (which cells, where they are in
// NASA's archive) and fullres.js downloads and renders them here. Two clicks:
// the first shows what it will download, the second starts it.

/** @type {any} */ let fullPlan = null;
let fullRunning = false;

/** @param {number} w @param {number} h shrunk crop size */
function showFullRes(w, h) {
  const box = $('#exFull');
  const k = info?.fullRes || 0;
  box.hidden = !k;
  if (!k || fullRunning) return;
  fullPlan = null;
  $('#exFullNote').textContent = `This picture is shrunk ${k} × ${k}. At full resolution the crop is ${(w * k).toLocaleString()} × ${(h * k).toLocaleString()} px. Your browser downloads the sky cells under it from NASA's archive and renders them with this recipe; nothing large goes through our server. Image only, 8-bit PNG. Needs a computer, not a phone.`;
  $('#exFullGo').textContent = 'Check the size';
  $('#exFullGo').hidden = false;
}

async function fullResGo() {
  if (!info || fullRunning) return;
  if (!fullPlan) { // first click: ask for the plan, show the size
    $('#exFullGo').textContent = 'Checking…';
    const r = await frameFetch(() => `/api/fullres/${encodeURIComponent(info.key)}`, { method: 'POST', body: JSON.stringify(params), headers: { 'Content-Type': 'application/json' } });
    if (!r || !r.ok) { $('#exFullNote').textContent = r ? await r.text() : 'No connection.'; $('#exFullGo').textContent = 'Check the size'; return; }
    fullPlan = await r.json();
    const gb = fullPlan.bytes / 1e9, mins = Math.max(1, Math.round(fullPlan.bytes / 10e6 / 60));
    $('#exFullNote').textContent = `${fullPlan.crop[2].toLocaleString()} × ${fullPlan.crop[3].toLocaleString()} px from ${fullPlan.cells.length} sky cell${fullPlan.cells.length === 1 ? '' : 's'}: up to ${gb.toFixed(1)} GB from NASA's archive, about ${mins} min at 10 MB/s, plus rendering. Keep this tab open.`;
    $('#exFullGo').textContent = `Download ${gb.toFixed(1)} GB and render`;
    return;
  }
  const plan = fullPlan, name = `roman_${info.dataset.id}_${info.region.id}_full_${plan.crop[2]}x${plan.crop[3]}.png`;
  fullRunning = true;
  $('#exFullGo').hidden = true;
  $('#exFullRun').hidden = false;
  const t0 = performance.now();
  try {
    const blob = await FullRes.render(plan, params, (f, st) => {
      /** @type {HTMLProgressElement} */ ($('#exFullBar')).value = f;
      $('#exFullStage').textContent = st;
    });
    download(blob, name);
    toast(`Saved ${name} · ${bytes(blob.size)} · ${Math.round((performance.now() - t0) / 60000)} min`);
  } catch (e) {
    toast('Full resolution stopped: ' + String(/** @type {any} */ (e)?.message || e));
  } finally {
    fullRunning = false;
    fullPlan = null;
    $('#exFullRun').hidden = true;
    $('#exFullGo').hidden = false;
    $('#exFullGo').textContent = 'Check the size';
  }
}
$('#exFullGo').onclick = fullResGo;
$('#exFullStop').onclick = () => FullRes.cancel();

// drop a picture with a gold edge on the editor to open its recipe
/** @param {File} f */
async function openFromPicture(f) {
  try {
    const bmp = await createImageBitmap(f), c = new OffscreenCanvas(bmp.width, bmp.height), g = /** @type {any} */ (c.getContext('2d'));
    g.drawImage(bmp, 0, 0);
    const got = await Plate.read(g.getImageData(0, 0, bmp.width, bmp.height));
    if (!got?.d || !got?.g) { toast('No Roman recipe found in this picture. It needs the gold edge, at its original size.'); return; }
    remixOf = null;
    load(got.d, got.g, got.p);
    toast(got.by ? `Opened @${got.by}'s recipe. Make it yours.` : 'Opened the recipe from this picture.');
  } catch { toast('Could not read this picture.'); }
}
addEventListener('dragover', (e) => { if (e.dataTransfer?.types.includes('Files')) e.preventDefault(); });
addEventListener('drop', (e) => {
  const f = e.dataTransfer?.files?.[0];
  if (!f || !f.type.startsWith('image/')) return;
  e.preventDefault();
  openFromPicture(f);
});
$('#btnExport').onclick = () => ($('#exportSheet').hidden ? openExport() : closeSheets());
$('#exGo').onclick = () => doExport();

async function share() {
  if (!info) return;
  writeHash();
  const posted = lastPost && lastPost.params === JSON.stringify(params);
  const url = posted ? `${location.origin}/p/${lastPost?.id}` : location.origin + location.pathname + location.hash + '&view=1';
  try {
    await navigator.clipboard.writeText(url);
    toast(posted ? 'Gallery link copied.' : 'Link copied. It opens this exact image, view first, edit on request.');
  } catch { toast('Copy the address bar to share this recipe.'); }
}

// ---------- post to the gallery -------------------------------------------------------------

/** @type {any} */ let me;
async function whoami() {
  if (me !== undefined) return me;
  try { me = (await (await fetch('/api/me')).json()).user; } catch { me = null; }
  return me;
}
async function openPost() {
  if (!info) return;
  closeSheets();
  const sh = $('#postSheet');
  sh.hidden = false;
  const u = await whoami();
  $('#postWho').innerHTML = u ? `Posting as <a class="text" href="/u/${u.handle}">@${u.handle}</a>` :
    `<a class="text accent" href="/login?next=${encodeURIComponent('/' + location.hash)}">Log in or create an account</a> to post`;
  $('#postGo').disabled = !u;
  $('#postFrom').textContent = remixOf ? 'A remix. The original is credited.' : '';
  const [, , w, h] = frameRect(params);
  $('#postSize').textContent = `${Math.round(w)} × ${Math.round(h)} px · ${info.dataset.synthetic ? (info.dataset.label || 'synthetic') : 'credit: ' + info.dataset.credit}`;
  const t = $('#postTitle');
  if (!t.value) t.value = info.region.name.toLowerCase() === 'all detectors' ? info.dataset.title : `${info.dataset.title}, ${info.region.name.toLowerCase()}`;
  t.focus();
  t.select();
}
async function doPost() {
  const btn = $('#postGo');
  btn.disabled = true;
  btn.textContent = 'Rendering…';
  try {
    const r = await fetch('/api/posts', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'roman' },
      body: JSON.stringify({ key: info.key, params, title: $('#postTitle').value, remixOf }),
    });
    const j = await r.json();
    if (!r.ok) throw new Error(j.error || r.statusText);
    lastPost = { id: j.post.id, params: JSON.stringify(params) };
    closeSheets();
    toast('Posted to the gallery.', { label: 'View', fn: () => { location.href = '/p/' + j.post.id; } });
  } catch (e) {
    toast('Could not post: ' + /** @type {Error} */ (e).message);
  } finally {
    btn.disabled = false;
    btn.textContent = 'Post';
  }
}
$('#btnPost').onclick = openPost;
$('#postGo').onclick = doPost;
$('#postTitle').addEventListener('keydown', (/** @type {KeyboardEvent} */ e) => { if (e.key === 'Enter') { e.preventDefault(); doPost(); } });

// ---------- view mode: a shared link opens as a picture, not an editor ------------------------

/** @param {boolean} on */
function setViewing(on) {
  $('#app').classList.toggle('viewing', on);
  $('#viewBar').hidden = !on;
  setInset();
  if (viewer.fitted || on) viewer.fit();
  if (!on && location.hash.includes('view=1')) writeHash();
}
$('#btnEdit').onclick = () => setViewing(false);
$('#btnUndo').onclick = () => undoRedo(-1);
$('#zoomPct').onclick = () => viewer.fit();

// ---------- viewer input --------------------------------------------------------------------------

const cv = /** @type {HTMLCanvasElement} */ ($('#gl'));
/** @type {Map<number,{x:number,y:number}>} */ const pointers = new Map();
let pinchDist = 0, lookTimer = 0;
/** @param {boolean} on */
const looking = (on, delay = 700) => {
  clearTimeout(lookTimer);
  if (on) $('#app').classList.add('looking');
  else lookTimer = setTimeout(() => $('#app').classList.remove('looking'), delay);
};
cv.addEventListener('pointerdown', (e) => {
  cv.setPointerCapture(e.pointerId);
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
  cv.classList.add('dragging');
  looking(true);
  if (pointers.size === 2) { const [a, b] = [...pointers.values()]; pinchDist = Math.hypot(a.x - b.x, a.y - b.y); }
});
cv.addEventListener('pointermove', (e) => {
  const dpr = viewer.dpr, r = cv.getBoundingClientRect();
  const p = pointers.get(e.pointerId);
  if (p) {
    if (pointers.size === 1) viewer.panBy((e.clientX - p.x) * dpr, (e.clientY - p.y) * dpr);
    else if (pointers.size === 2) {
      const before = [...pointers.values()].map((q) => ({ ...q }));
      p.x = e.clientX; p.y = e.clientY;
      const [a, b] = [...pointers.values()];
      const d = Math.hypot(a.x - b.x, a.y - b.y);
      const mx = ((a.x + b.x) / 2 - r.left) * dpr, my = ((a.y + b.y) / 2 - r.top) * dpr;
      const pmx = ((before[0].x + before[1].x) / 2 - r.left) * dpr, pmy = ((before[0].y + before[1].y) / 2 - r.top) * dpr;
      viewer.panBy(mx - pmx, my - pmy);
      if (pinchDist > 0) viewer.zoomAt(d / pinchDist, mx, my);
      pinchDist = d;
      return;
    }
    p.x = e.clientX; p.y = e.clientY;
  }
  if (e.pointerType === 'mouse' || pointers.size === 1) readout((e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
});
/** @param {PointerEvent} e */
const up = (e) => {
  pointers.delete(e.pointerId);
  if (!pointers.size) { cv.classList.remove('dragging'); looking(false); if (params?.crop) commit(); }
  pinchDist = 0;
};
cv.addEventListener('pointerup', up);
cv.addEventListener('pointercancel', up);
cv.addEventListener('pointerleave', () => { if (!phone()) $('#coords').classList.remove('on'); });
cv.addEventListener('wheel', (e) => {
  e.preventDefault();
  looking(true);
  looking(false, 900);
  const r = cv.getBoundingClientRect(), dpr = viewer.dpr;
  const dy = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaY;
  viewer.zoomAt(Math.exp(-dy * 0.0016), (e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
  if (params?.crop) { clearTimeout(commitTimer); commitTimer = setTimeout(commit, 500); }
}, { passive: false });
cv.addEventListener('dblclick', (e) => {
  const r = cv.getBoundingClientRect(), dpr = viewer.dpr;
  viewer.zoomAt(e.shiftKey ? 0.5 : 2, (e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
});

/** "05:35:16.80" → 05h 35m 16.8s @param {string} s */
const raFmt = (s) => { const [h, m, x] = s.split(':'); return `${h}h ${m}m ${(+x).toFixed(1).padStart(4, '0')}s`; };
/** "-05:23:24.0" → −05° 23′ 24″ @param {string} s */
const decFmt = (s) => { const [d, m, x] = s.split(':'); return `${d.replace('-', '−')}° ${m}′ ${(+x).toFixed(0).padStart(2, '0')}″`; };
let readSeq = 0, readTimer = 0;
/** @param {number} sx @param {number} sy */
function readout(sx, sy) {
  if (!info) return;
  const [ix, iy] = viewer.toImage(sx, sy).map(Math.floor);
  const el = $('#coords');
  if (ix < 0 || iy < 0 || ix >= info.w || iy >= info.h) { el.classList.remove('on'); return; }
  clearTimeout(readTimer);
  readTimer = setTimeout(async () => {
    const seq = ++readSeq;
    const r = await frameFetch(() => `/api/pixel/${encodeURIComponent(info.key)}?x=${ix}&y=${iy}`);
    if (!r || !r.ok || seq !== readSeq) return;
    const p = await r.json();
    let t = p.hasWcs ? `α ${raFmt(p.raStr)}   δ ${decFmt(p.decStr)}` : `x ${ix}  y ${iy}`;
    if (mode === 'geek') t += '   ' + p.values.map((/** @type {any} */ v) => `${v.filter} ${fmt(v.raw)}→${fmt(v.calibrated)}`).join('  ');
    el.textContent = t;
    el.classList.add('on');
  }, 30);
}

viewer.onView = () => {
  if (!info) return;
  $('#zoomPct').textContent = Math.round((viewer.zoom / viewer.dpr) * 100) + '%';
  const g = viewer.gpuMs;
  $('#perf').textContent = mode === 'geek' ? (isFinite(g) ? `gpu ${g.toFixed(2)} ms` : `cpu ${viewer.cpuMs.toFixed(2)} ms`) + ` · ${bytes(viewer.bytes)}` : '';
  if (aspect !== 'none' && params && !intro) updateCrop();
};
addEventListener('resize', () => { setInset(); if (aspect !== 'none') updateCrop(); });

// ---------- keyboard -------------------------------------------------------------------------------

addEventListener('keydown', (e) => {
  const tgt = /** @type {HTMLElement} */ (e.target instanceof Element ? e.target : document.body);
  if (intro) { if (e.key === 'Escape' || e.key === 'Enter') { e.preventDefault(); intro.skip(); } return; }
  if (tgt.matches('input[type=number], select, input[type=text]')) { if (e.key === 'Escape') closeSheets(); return; }
  const mod = e.metaKey || e.ctrlKey;
  if (mod && e.key.toLowerCase() === 'z') { e.preventDefault(); undoRedo(e.shiftKey ? 1 : -1); return; }
  if (mod || e.altKey) return;
  if (e.key === '\\') { e.preventDefault(); compare(true); return; }
  if (!$('#exportSheet').hidden && e.key === 'Enter' && !tgt.matches('button')) { e.preventDefault(); doExport(); return; }
  if (!$('#picker').hidden) { // the sky map has the keys while it is open
    /** @type {Record<string, () => void>} */
    const mk = {
      w: () => (sky.local ? showWholeSky() : pickDs && selectDataset(pickDs, selRegion || undefined)),
      '+': () => sky.zoomBy(0.6), '=': () => sky.zoomBy(0.6), '-': () => sky.zoomBy(1 / 0.6), 0: () => sky.fit(),
      d: closeSheets, Escape: closeSheets,
    };
    const f = mk[e.key] || mk[e.key.toLowerCase()];
    if (f && !tgt.matches('input')) { e.preventDefault(); f(); }
    return;
  }
  const pan = 80 * viewer.dpr;
  /** @type {Record<string, () => void>} */
  const keys = {
    g: () => setMode(mode === 'guided' ? 'geek' : 'guided'),
    d: () => ($('#picker').hidden ? openPicker() : closeSheets()),
    e: () => ($('#exportSheet').hidden ? openExport() : doExport()),
    s: share,
    p: openPost,
    r: resetAuto,
    x: surprise,
    m: () => { if (!info) return; const ids = $$('#moods button').map((b) => b.dataset.mood); applyMood(ids[(ids.indexOf(params.mood) + 1) % ids.length]); },
    '[': () => { if (params) { params.ex = Math.max(-2, params.ex - 0.1); changed(); } },
    ']': () => { if (params) { params.ex = Math.min(2, params.ex + 0.1); changed(); } },
    f: () => viewer.fit(),
    1: () => viewer.oneToOne(),
    '+': () => viewer.zoomAt(1.5, cv.width / 2, cv.height / 2),
    '=': () => viewer.zoomAt(1.5, cv.width / 2, cv.height / 2),
    '-': () => viewer.zoomAt(1 / 1.5, cv.width / 2, cv.height / 2),
    ArrowLeft: () => viewer.panBy(pan, 0),
    ArrowRight: () => viewer.panBy(-pan, 0),
    ArrowUp: () => viewer.panBy(0, pan),
    ArrowDown: () => viewer.panBy(0, -pan),
    h: () => { $('#app').classList.toggle('bare'); setInset(); if (viewer.fitted) viewer.fit(); if (aspect !== 'none') updateCrop(); },
    '?': () => { $('#keys').hidden = !$('#keys').hidden; },
    Escape: closeSheets,
  };
  if (tgt.matches('input[type=range]') && e.key.startsWith('Arrow')) return;
  if (tgt.closest('#pad') && e.key.startsWith('Arrow')) return;
  const fn = keys[e.key] || keys[e.key.toLowerCase()];
  if (fn) { e.preventDefault(); fn(); }
});
addEventListener('keyup', (e) => { if (e.key === '\\') compare(false); });
addEventListener('blur', () => compare(false));

// ---------- intro -------------------------------------------------------------------------------------

/** @param {boolean} [replay] */
function startIntro(replay) {
  $('#app').classList.add('intro');
  intro = new Intro(viewer, (seen) => {
    intro = null;
    $('#app').classList.remove('intro');
    if (seen) localStorage.setItem('introSeen', '1');
    if (params) viewer.setUniforms(toUniforms(params));
  });
  if (replay && info) intro.ready(info, params, toUniforms);
}

// ---------- start ---------------------------------------------------------------------------------------

setMode(mode);
const fromHash = readHash();
const last = (() => { try { return JSON.parse(localStorage.getItem('last') || 'null'); } catch { return null; } })();
const toSky = location.hash === '#explore' || location.hash === '#sky';
if (!fromHash && !toSky && last && !localStorage.getItem('introSeen') && !reduceMotion) startIntro();
if (fromHash) {
  remixOf = fromHash.remix && /^[a-z2-9]{12}$/.test(fromHash.remix) ? fromHash.remix : null;
  if (fromHash.view) setViewing(true);
  load(fromHash.d, fromHash.g, fromHash.recipe);
}
else if (toSky) { $('#empty').hidden = false; openPicker({ whole: true }); } // from the site's Sky map link
else if (last) load(last.d, last.g);
else { $('#empty').hidden = false; openPicker({ whole: true }); } // nothing to open: go straight to the sky
addEventListener('hashchange', () => {
  const h = readHash();
  if (h && info && (h.d !== info.dataset.id || h.g !== info.region.id)) load(h.d, h.g, h.recipe);
});

// debugging hook (console): roman.viewer, roman.params, roman.info
Object.defineProperty(window, 'roman', { value: { viewer, get params() { return params; }, get info() { return info; } } });
