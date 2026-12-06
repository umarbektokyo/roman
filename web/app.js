// @ts-check
// UI glue. Image math lives in Go (core/pipeline) and the shader (gl.js).
import { Viewer, weights, hueRGB } from './gl.js';

/** @param {string} s @returns {any} */
const $ = (s) => document.querySelector(s);
/** @param {string} s @returns {any[]} */
const $$ = (s) => [...document.querySelectorAll(s)];
const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)').matches;

/** @type {any} */ let info = null;       // FrameInfo from the server
/** @type {any} */ let params = null;     // current recipe (pipeline.Params JSON)
/** @type {any} */ let auto = null;       // server's auto params for this frame
let mode = localStorage.getItem('mode') || 'guided';
/** @type {string[]} */ let undo = [];
/** @type {string[]} */ let redo = [];
let lastCommitted = '';
/** @type {any} */ let pendingRecipe = null;

const viewer = new Viewer($('#gl'));

// ---------- helpers ----------------------------------------------------------

/** @param {number} v @param {number} [d] */
const fmt = (v, d = 3) => {
  if (v == null || !isFinite(v)) return '—';
  const a = Math.abs(v);
  if (a !== 0 && (a < 1e-3 || a >= 1e5)) return v.toExponential(d - 1).replace('e', 'e');
  return v.toFixed(Math.max(0, d - Math.max(0, Math.floor(Math.log10(a || 1)) + 1)));
};
/** @param {number} n */
const bytes = (n) => (n > 1e9 ? (n / 1e9).toFixed(1) + ' GB' : n > 1e6 ? (n / 1e6).toFixed(0) + ' MB' : (n / 1e3).toFixed(0) + ' kB');
const clone = (/** @type {any} */ o) => JSON.parse(JSON.stringify(o));

let toastTimer = 0;
/** @param {string} msg @param {{label:string, fn:()=>void}} [action] */
function toast(msg, action) {
  const t = $('#toast');
  t.textContent = msg;
  if (action) {
    const b = document.createElement('button');
    b.className = 'link';
    b.textContent = action.label;
    b.onclick = () => { action.fn(); t.classList.remove('on'); };
    t.append(b);
  }
  t.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('on'), action ? 6000 : 2400);
}

// ---------- color moods (mirror of core/color.Hues) ---------------------------

/** @param {any} mood */
function moodHues(mood) {
  const lam = info.channels.map((/** @type {any} */ c) => c.wavelengthUm);
  if (lam.length === 1) return [-1];
  let s = mood.short, l = mood.long;
  if (lam.length === 2) { s -= 25; l += 30; }
  const order = lam.map((/** @type {number} */ _, /** @type {number} */ i) => i).sort((/** @type {number} */ a, /** @type {number} */ b) => lam[a] - lam[b]);
  const h = new Array(lam.length);
  order.forEach((ci, rank) => { h[ci] = (((s + (l - s) * rank / (lam.length - 1)) % 360) + 360) % 360; });
  return h;
}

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
  changed(true);
}

// ---------- params → GPU ------------------------------------------------------

/** @param {any} p */
function toUniforms(p) {
  const sc = info.scales;
  const hues = p.ch.map((/** @type {any} */ c) => (p.stg.co ? c.h : -1));
  const w = weights(hues, p.ch.map((/** @type {any} */ c) => c.on));
  return {
    black: p.ch.map((/** @type {any} */ c, /** @type {number} */ i) => c.b / sc[i]),
    white: p.ch.map((/** @type {any} */ c, /** @type {number} */ i) => c.w / sc[i]),
    sigma: info.stats.map((/** @type {any} */ s, /** @type {number} */ i) => s.sigma / sc[i]),
    bg: info.stats.map((/** @type {any} */ s, /** @type {number} */ i) => s.background.map((/** @type {number} */ v) => v / sc[i])),
    w,
    expo: 2 ** p.ex,
    soft: p.soft,
    sat: p.sat,
    hl: p.hl,
    dn: p.dn,
    stretch: ['asinh', 'log', 'sqrt', 'linear'].indexOf(p.st),
    preserve: p.pc,
    stages: p.stg,
  };
}

// ---------- state changes, undo, recipe URL -----------------------------------

let commitTimer = 0;
/** @param {boolean} [commitNow] */
function changed(commitNow) {
  viewer.setUniforms(toUniforms(params));
  syncControls();
  clearTimeout(commitTimer);
  if (commitNow) commit();
  else commitTimer = setTimeout(commit, 350);
}

function commit() {
  const s = JSON.stringify(params);
  if (s === lastCommitted) return;
  if (lastCommitted) undo.push(lastCommitted);
  if (undo.length > 200) undo.shift();
  redo = [];
  lastCommitted = s;
  $('#btnUndo').disabled = undo.length === 0;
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
  viewer.setUniforms(toUniforms(params));
  syncControls();
  writeHash();
  $('#btnUndo').disabled = undo.length === 0;
}

const round = (/** @type {string} */ _k, /** @type {any} */ v) => (typeof v === 'number' ? +v.toPrecision(5) : v);
/** @param {any} p */
const encodeRecipe = (p) => btoa(unescape(encodeURIComponent(JSON.stringify(p, round)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
/** @param {string} s */
const decodeRecipe = (s) => JSON.parse(decodeURIComponent(escape(atob(s.replace(/-/g, '+').replace(/_/g, '/')))));

function writeHash() {
  if (!info) return;
  const h = new URLSearchParams({ d: info.dataset.id, g: info.region.id, p: encodeRecipe(params) });
  history.replaceState(null, '', '#' + h.toString());
}

function readHash() {
  const h = new URLSearchParams(location.hash.slice(1));
  const d = h.get('d'), g = h.get('g'), p = h.get('p');
  if (!d || !g) return null;
  let recipe = null;
  try { recipe = p ? decodeRecipe(p) : null; } catch { toast('The recipe in this link is damaged; using auto settings.'); }
  return { d, g, recipe };
}

// ---------- guided controls ---------------------------------------------------

const guided = {
  cBright: { get: () => params.ex, set: (/** @type {number} */ v) => { params.ex = v; }, out: (/** @type {number} */ v) => (v >= 0 ? '+' : '') + v.toFixed(2) + ' EV' },
  // contrast: softening relative to auto, as a power of 4 (−1 … +1)
  cContrast: { get: () => Math.log(params.soft / auto.soft) / Math.log(4), set: (/** @type {number} */ v) => { params.soft = auto.soft * 4 ** v; }, out: (/** @type {number} */ v) => (v >= 0 ? '+' : '') + v.toFixed(2) },
  cStars: { get: () => params.hl, set: (/** @type {number} */ v) => { params.hl = v; }, out: (/** @type {number} */ v) => Math.round(v * 100) + '%' },
  cNoise: { get: () => params.dn, set: (/** @type {number} */ v) => { params.dn = v; }, out: (/** @type {number} */ v) => Math.round(v * 100) + '%' },
};
/** @type {Record<string,string>} */
const outIds = { cBright: 'oBright', cContrast: 'oContrast', cStars: 'oStars', cNoise: 'oNoise' };

for (const [id, g] of Object.entries(guided)) {
  const el = $('#' + id);
  el.addEventListener('input', () => { if (!params) return; g.set(+el.value); changed(); });
  el.addEventListener('change', () => commit());
  el.addEventListener('dblclick', () => { if (!params) return; g.set(+(/** @type {any} */ ({ cBright: 0, cContrast: 0, cStars: auto.hl, cNoise: auto.dn })[id])); changed(true); });
}
$('#btnAuto').onclick = resetAuto;

function resetAuto() {
  if (!auto) return;
  params = clone(auto);
  changed(true);
  toast('Back to auto settings', { label: 'Undo', fn: () => undoRedo(-1) });
}

function buildMoods() {
  const box = $('#moods');
  box.textContent = '';
  const list = info.prestretched ? [{ id: 'source', name: 'Source', desc: 'Colors exactly as published.' }, ...info.moods] : info.moods;
  for (const m of list) {
    const b = document.createElement('button');
    b.dataset.mood = m.id;
    const sw = document.createElement('span');
    sw.className = 'swatch';
    const hues = m.id === 'source' ? auto.ch.map((/** @type {any} */ c) => c.h) : moodHues(m);
    const order = info.channels.map((/** @type {any} */ _, /** @type {number} */ i) => i).sort((/** @type {number} */ a, /** @type {number} */ b) => info.channels[a].wavelengthUm - info.channels[b].wavelengthUm);
    for (const i of order) {
      const c = m.sat === 0 ? [0.8, 0.8, 0.8] : hueRGB(hues[i]);
      const s = document.createElement('i');
      s.style.background = `rgb(${c.map((/** @type {number} */ v) => Math.round(v * 255)).join(',')})`;
      sw.append(s);
    }
    b.append(sw, m.name);
    b.title = m.desc;
    b.onclick = () => applyMood(m.id);
    box.append(b);
  }
}

// ---------- geek controls -----------------------------------------------------

const stageDefs = [
  { k: null, name: 'Fill hot pixels', where: 'server' },
  { k: 'bg', name: 'Remove sky gradient (plane fit)', where: 'server' },
  { k: 'dn', name: 'Noise cleanup', where: 'gpu' },
  { k: null, name: 'Black / white point', where: 'gpu' },
  { k: 'co', name: 'Filters → color', where: 'gpu' },
  { k: 'st', name: 'Stretch', where: 'gpu' },
  { k: null, name: 'Saturation', where: 'gpu' },
  { k: 'hl', name: 'Highlight roll-off', where: 'gpu' },
];

function buildGeek() {
  const box = $('#chans');
  box.textContent = '';
  info.channels.forEach((/** @type {any} */ ch, /** @type {number} */ i) => {
    const d = document.createElement('div');
    d.className = 'chan';
    d.dataset.i = String(i);
    d.innerHTML = `<div class="head"><span class="dot"></span><span class="name">${ch.filter}</span>
      <span class="lam">${ch.wavelengthUm ? ch.wavelengthUm.toFixed(3) + ' µm' : ''}</span>
      <label><input type="checkbox" class="on"> on</label></div>
      <canvas class="hist" width="520" height="80" aria-label="Histogram of ${ch.filter}: drag to set black and white"></canvas>
      <div class="bw"><input type="number" class="b num" step="any" aria-label="black"><input type="number" class="w num" step="any" aria-label="white">
      <input type="range" class="hue" min="-1" max="359" step="1" aria-label="hue"></div>`;
    const q = (/** @type {string} */ s) => /** @type {any} */ (d.querySelector(s));
    q('.on').onchange = () => { params.ch[i].on = q('.on').checked; changed(true); };
    q('.b').onchange = () => { params.ch[i].b = +q('.b').value; changed(true); };
    q('.w').onchange = () => { params.ch[i].w = +q('.w').value; changed(true); };
    q('.hue').oninput = () => { params.ch[i].h = +q('.hue').value; params.mood = 'custom'; changed(); };
    histDrag(q('.hist'), i);
    box.append(d);
  });
  const st = $('#stages');
  st.textContent = '';
  for (const s of stageDefs) {
    const li = document.createElement('li');
    li.innerHTML = `<span>${s.name}</span><span class="where">${s.where}</span>`;
    if (s.k) {
      li.dataset.k = s.k;
      li.tabIndex = 0;
      li.onclick = li.onkeydown = (/** @type {any} */ e) => {
        if (e.type === 'keydown' && e.key !== 'Enter' && e.key !== ' ') return;
        e.preventDefault();
        params.stg[/** @type {string} */ (s.k)] = !params.stg[/** @type {string} */ (s.k)];
        changed(true);
      };
    } else li.className = 'fixed';
    st.append(li);
  }
  const kv = [
    ['Size', `${info.w} × ${info.h} px`],
    ['Filters', info.channels.map((/** @type {any} */ c) => c.filter).join(' ')],
    ['Unit', info.channels[0]?.unit || '—'],
    ['Levels', info.levels.length + ' × ' + info.tileSize + '² tiles'],
  ];
  if (info.wcs) {
    const cd = info.wcs.cd;
    kv.push(['Pixel scale', (Math.sqrt(Math.abs(cd[0][0] * cd[1][1] - cd[0][1] * cd[1][0])) * 3600).toFixed(3) + '″']);
  }
  kv.push(['Server', `fetch ${info.timing.fetch.toFixed(0)} · prep ${info.timing.prepare.toFixed(0)} · tiles ${info.timing.pyramid.toFixed(0)} ms`]);
  for (const n of info.notes) kv.push(['Note', n]);
  $('#frameInfo').innerHTML = kv.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join('');
}

/** drag on a histogram: nearest of black/white follows the pointer @param {HTMLCanvasElement} cv @param {number} i */
function histDrag(cv, i) {
  /** @type {'b'|'w'|null} */ let which = null;
  const val = (/** @type {PointerEvent} */ e) => {
    const h = info.stats[i].hist, r = cv.getBoundingClientRect();
    return histV(h, Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1));
  };
  cv.onpointerdown = (e) => {
    const v = val(e), c = params.ch[i];
    which = Math.abs(v - c.b) < Math.abs(v - c.w) ? 'b' : 'w';
    cv.setPointerCapture(e.pointerId);
    cv.onpointermove(e);
  };
  cv.onpointermove = (e) => {
    if (!which) return;
    const c = params.ch[i], v = val(e);
    if (which === 'b') c.b = Math.min(v, c.w - 1e-9); else c.w = Math.max(v, c.b + 1e-9);
    changed();
  };
  cv.onpointerup = () => { which = null; commit(); };
}

// histogram axis: asinh-scaled (mirror of pipeline.Histogram.HistX)
/** @param {any} h @param {number} v */
const histX = (h, v) => Math.asinh((v - h.lo) / h.k) / Math.asinh((h.hi - h.lo) / h.k);
/** @param {any} h @param {number} x */
const histV = (h, x) => h.lo + h.k * Math.sinh(x * Math.asinh((h.hi - h.lo) / h.k));

/** @param {HTMLCanvasElement} cv @param {number} i */
function drawHist(cv, i) {
  const g = /** @type {CanvasRenderingContext2D} */ (cv.getContext('2d'));
  const h = info.stats[i].hist, W = cv.width, H = cv.height;
  g.clearRect(0, 0, W, H);
  if (!h.counts.length) return;
  const max = Math.log1p(Math.max(...h.counts));
  const c = params.ch[i];
  const rgb = hueRGB(params.stg.co ? c.h : -1).map((v) => Math.round(80 + v * 150));
  g.fillStyle = `rgba(${rgb.join(',')},0.75)`;
  const bw = W / h.counts.length;
  h.counts.forEach((/** @type {number} */ n, /** @type {number} */ k) => {
    const y = (Math.log1p(n) / max) * (H - 4);
    g.fillRect(k * bw, H - y, Math.max(1, bw - 0.5), y);
  });
  g.fillStyle = '#ff5b24';
  for (const v of [c.b, c.w]) g.fillRect(Math.round(Math.min(Math.max(histX(h, v), 0), 1) * (W - 2)), 0, 2, H);
}

function drawCurve() {
  const svg = $('#curve');
  const f = (/** @type {number} */ x) => {
    if (!params.stg.st) return x;
    const b = Math.max(params.soft, 1e-6);
    switch (params.st) {
      case 'asinh': return Math.asinh(x / b) / Math.asinh(1 / b);
      case 'log': return Math.log1p(x / b) / Math.log1p(1 / b);
      case 'sqrt': return Math.sqrt(x);
      default: return x;
    }
  };
  let d = '';
  for (let k = 0; k <= 100; k++) d += `${k ? 'L' : 'M'}${k},${(100 - Math.min(f((k / 100) * 2 ** params.ex), 1) * 100).toFixed(2)}`;
  svg.innerHTML = `<path d="M0,100 L100,0" stroke="#24282e" fill="none" vector-effect="non-scaling-stroke"/>
    <path d="${d}" stroke="#e4e6ea" fill="none" stroke-width="1" vector-effect="non-scaling-stroke"/>`;
}

$('#gStretch').onchange = () => { params.st = $('#gStretch').value; changed(true); };
$('#gPreserve').onchange = () => { params.pc = $('#gPreserve').checked; changed(true); };
/** @type {[string, string, number, number][]} */
const geekNums = [['gSoft', 'soft', 1e-6, 100], ['gSat', 'sat', 0, 4], ['gExpo', 'ex', -6, 6], ['gHL', 'hl', 0, 1], ['gDn', 'dn', 0, 1]];
for (const [id, k, lo, hi] of geekNums) {
  $('#' + id).onchange = () => {
    const v = +$('#' + id).value;
    if (isFinite(v)) params[k] = Math.min(Math.max(v, lo), hi);
    changed(true);
  };
}

function syncControls() {
  if (!params) return;
  for (const [id, g] of Object.entries(guided)) {
    const v = g.get();
    if (document.activeElement !== $('#' + id)) $('#' + id).value = String(v);
    $('#' + outIds[id]).textContent = g.out(v);
  }
  const mood = params.mood;
  $$('#moods button').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.mood === mood)));
  const m = info.moods.find((/** @type {any} */ x) => x.id === mood);
  $('#oMood').textContent = m ? m.name : mood === 'source' ? 'Source' : 'Custom';
  if (mode !== 'geek') return;
  $$('.chan').forEach((d) => {
    const i = +d.dataset.i, c = params.ch[i];
    d.classList.toggle('off', !c.on);
    d.querySelector('.on').checked = c.on;
    const set = (/** @type {string} */ s, /** @type {number} */ v) => { const el = d.querySelector(s); if (document.activeElement !== el) el.value = +v.toPrecision(5); };
    set('.b', c.b);
    set('.w', c.w);
    d.querySelector('.hue').value = c.h;
    const rgb = hueRGB(params.stg.co ? c.h : -1).map((v) => Math.round(v * 255));
    d.querySelector('.dot').style.background = `rgb(${rgb.join(',')})`;
    drawHist(d.querySelector('.hist'), i);
  });
  $('#gStretch').value = params.st;
  $('#gPreserve').checked = params.pc;
  for (const [id, k] of geekNums) if (document.activeElement !== $('#' + id)) $('#' + id).value = +params[k].toPrecision(4);
  $$('#stages li[data-k]').forEach((li) => li.classList.toggle('off', !params.stg[li.dataset.k]));
  drawCurve();
}

/** @param {string} m */
function setMode(m) {
  mode = m;
  localStorage.setItem('mode', m);
  $$('.seg button').forEach((b) => b.setAttribute('aria-selected', String(b.dataset.mode === m)));
  $('#guided').hidden = m !== 'guided';
  $('#geek').hidden = m !== 'geek';
  syncControls();
}
$$('.seg button').forEach((b) => (b.onclick = () => setMode(b.dataset.mode)));

// ---------- loading -----------------------------------------------------------

/** @type {EventSource|null} */ let es = null;
/** @param {string} dataset @param {string} region @param {any} [recipe] */
function load(dataset, region, recipe) {
  closeDrawers();
  if (es) es.close();
  $('#empty').hidden = true;
  $('#loader').hidden = false;
  $('#loaderStage').textContent = 'connecting';
  $('#loaderBar').style.width = '0%';
  $('#loaderNum').textContent = '0%';
  const t0 = performance.now();
  es = new EventSource(`/api/load?dataset=${encodeURIComponent(dataset)}&region=${encodeURIComponent(region)}`);
  es.addEventListener('progress', (e) => {
    const p = JSON.parse(/** @type {MessageEvent} */ (e).data);
    $('#loaderStage').textContent = p.stage || 'working';
    $('#loaderBar').style.width = (p.frac * 100).toFixed(1) + '%';
    $('#loaderNum').textContent = Math.round(p.frac * 100) + '%';
  });
  es.addEventListener('ready', (e) => {
    es?.close();
    es = null;
    ready(JSON.parse(/** @type {MessageEvent} */ (e).data), recipe, performance.now() - t0);
  });
  es.addEventListener('fail', (e) => {
    es?.close();
    es = null;
    $('#loader').hidden = true;
    if (!info) $('#empty').hidden = false;
    toast('Could not load: ' + JSON.parse(/** @type {MessageEvent} */ (e).data).error);
  });
  es.onerror = () => {
    if (!es) return;
    es.close();
    es = null;
    $('#loader').hidden = true;
    if (!info) $('#empty').hidden = false;
    toast('Connection to the server was lost while loading.');
  };
}

/** @param {any} fi @param {any} recipe @param {number} ms */
function ready(fi, recipe, ms) {
  info = fi;
  auto = fi.auto;
  params = clone(auto);
  if (recipe && recipe.ch?.length === fi.channels.length) params = { ...params, ...recipe };
  else if (recipe) toast('That recipe was made for different filters; using auto settings.');
  undo = [];
  redo = [];
  lastCommitted = '';
  $('#btnUndo').disabled = true;
  localStorage.setItem('last', JSON.stringify({ d: fi.dataset.id, g: fi.region.id }));
  $('#loader').hidden = true;
  $('#crumb').textContent = `${fi.dataset.title} · ${fi.region.name}`;
  $('#synthBadge').hidden = !fi.dataset.synthetic;
  $('#credit').textContent = (fi.dataset.synthetic ? '' : 'Credit: ') + fi.dataset.credit;
  viewer.setFrame(fi);
  buildMoods();
  buildGeek();
  commit();
  syncControls();
  develop(params);
  console.info(`loaded ${fi.key} in ${ms.toFixed(0)} ms`, fi.timing);
}

/**
 * "Developing" the image: tween from a dark, flat, grey rendering to the
 * recipe, like a print appearing in the tray. ~1.6 s, skipped for reduced motion.
 * @param {any} target
 */
function develop(target) {
  if (reduceMotion) { viewer.setUniforms(toUniforms(target)); return; }
  const from = { ...clone(target), ex: target.ex - 3.5, soft: Math.max(1, target.soft), sat: 0, hl: 0, dn: 0 };
  const keys = ['ex', 'soft', 'sat', 'hl', 'dn'];
  const t0 = performance.now(), dur = 1600;
  const step = () => {
    if (params !== target) return; // user already changed something
    const t = Math.min((performance.now() - t0) / dur, 1);
    const e = 1 - (1 - t) ** 3;
    /** @type {any} */ const p = clone(target);
    for (const k of keys) p[k] = k === 'soft' ? Math.exp(Math.log(from.soft) + (Math.log(target.soft) - Math.log(from.soft)) * e) : from[k] + (target[k] - from[k]) * e;
    viewer.setUniforms(toUniforms(p));
    if (t < 1) requestAnimationFrame(step);
  };
  step();
}

// ---------- picker ------------------------------------------------------------

/** @type {any[]} */ let datasets = [];
/** @type {any} */ let selDs = null;
/** @type {string|null} */ let selRegion = null;

async function openPicker() {
  $('#picker').hidden = false;
  $('#keys').hidden = true;
  try {
    datasets = (await (await fetch('/api/datasets')).json()) || [];
  } catch {
    toast('Server not reachable.');
    return;
  }
  const list = $('#dsList');
  list.textContent = '';
  if (!datasets.length) list.innerHTML = '<li class="dim" style="padding:16px">No datasets. Put files in data/images or data/asdf.</li>';
  for (const d of datasets) {
    const li = document.createElement('li');
    const b = document.createElement('button');
    const kind = d.synthetic ? 'SYNTHETIC' : d.kind === 'image' ? 'PRESS IMAGE' : 'ASDF';
    b.innerHTML = `<span class="date">${d.date || '—'}</span><span class="kind ${d.synthetic ? 'synthetic' : ''}">${kind}</span><span class="t">${d.title}</span>`;
    b.onclick = () => selectDataset(d);
    b.dataset.id = d.id;
    li.append(b);
    list.append(li);
  }
  const cur = info ? datasets.find((d) => d.id === info.dataset.id) : datasets[0];
  if (cur) selectDataset(cur, info?.region.id);
  /** @type {any} */ (list.querySelector('button'))?.focus();
}

/** @param {any} d @param {string} [region] */
async function selectDataset(d, region) {
  selDs = d;
  $$('#dsList button').forEach((b) => b.setAttribute('aria-current', String(b.dataset.id === d.id)));
  const box = $('#dsDetail');
  box.innerHTML = `<h4>${d.title}</h4><p>${d.description || ''}</p><p class="dim">${d.synthetic ? '' : 'Credit: '}${d.credit}</p><div class="dim">loading regions…</div>`;
  let regions = [];
  try {
    const r = await fetch(`/api/datasets/${encodeURIComponent(d.id)}/regions`);
    if (!r.ok) throw new Error(await r.text());
    regions = (await r.json()) || [];
  } catch (e) {
    box.querySelector('.dim:last-child').textContent = 'Could not list regions: ' + /** @type {Error} */ (e).message;
    return;
  }
  selRegion = region && regions.some((/** @type {any} */ r) => r.id === region) ? region : regions[0]?.id;
  const draw = () => {
    const W = 300, H = 300 * Math.max(0.2, Math.min(1.2, regions[0] ? regions[0].height / regions[0].width : 1));
    const rects = regions.filter((/** @type {any} */ r) => r.id !== 'mosaic').map((/** @type {any} */ r) =>
      `<rect data-id="${r.id}" class="${r.id === selRegion ? 'sel' : ''}" x="${r.box[0] * W}" y="${r.box[1] * H}" width="${r.box[2] * W}" height="${r.box[3] * H}"/>
       <text x="${(r.box[0] + r.box[2] / 2) * W}" y="${(r.box[1] + r.box[3] / 2) * H + 3}" text-anchor="middle">${r.id.replace('WFI', '')}</text>`).join('');
    const mosaicSel = selRegion === 'mosaic' ? `<rect class="sel" x="0" y="0" width="${W}" height="${H}" style="pointer-events:none"/>` : '';
    box.innerHTML = `<h4>${d.title}</h4><p>${d.description || ''}</p>
      <svg class="foot" viewBox="-2 -2 ${W + 4} ${H + 4}" aria-label="Detector footprint">${rects}${mosaicSel}</svg>
      <ol class="regions">${regions.map((/** @type {any} */ r) => `<li data-id="${r.id}"><input type="radio" name="rg" ${r.id === selRegion ? 'checked' : ''} aria-label="${r.name}">
        <span>${r.name} <span class="dim">· ${r.filters.join(' ')}</span></span>
        <span class="num">${r.width}×${r.height} · ${bytes(r.bytes)}</span></li>`).join('')}</ol>
      <button class="primary" id="btnDevelop">${d.ready ? 'Develop' : 'Download & develop'}</button>
      <p class="dim" style="margin-top:12px">${d.synthetic ? d.credit : 'Credit: ' + d.credit}</p>`;
    box.querySelectorAll('[data-id]').forEach((/** @type {any} */ el) => (el.onclick = () => { selRegion = el.dataset.id; draw(); }));
    box.querySelector('#btnDevelop').onclick = () => load(d.id, /** @type {string} */ (selRegion));
  };
  draw();
}

function closeDrawers() { $('#picker').hidden = true; $('#keys').hidden = true; }
$('#btnData').onclick = () => ($('#picker').hidden ? openPicker() : closeDrawers());
$$('[data-open-picker]').forEach((b) => (b.onclick = openPicker));
$$('[data-close]').forEach((b) => (b.onclick = closeDrawers));
$('#btnKeys').onclick = () => { $('#keys').hidden = !$('#keys').hidden; $('#picker').hidden = true; };

// ---------- export & share ----------------------------------------------------

async function exportPNG(bits = 16) {
  if (!info) return;
  toast(`Rendering ${info.w}×${info.h} at ${bits}-bit…`);
  const t0 = performance.now();
  const r = await fetch(`/api/export/${encodeURIComponent(info.key)}?bits=${bits}`, { method: 'POST', body: JSON.stringify(params), headers: { 'Content-Type': 'application/json' } });
  if (!r.ok) { toast('Export failed: ' + (await r.text())); return; }
  const blob = await r.blob();
  const name = (r.headers.get('Content-Disposition') || '').match(/filename="([^"]+)"/)?.[1] || 'roman.png';
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
  toast(`Saved ${name} · ${bytes(blob.size)} · ${((performance.now() - t0) / 1000).toFixed(1)} s`);
}
$('#btnExport').onclick = () => exportPNG(16);

async function share() {
  if (!info) return;
  writeHash();
  try {
    await navigator.clipboard.writeText(location.href);
    toast('Link copied. It reproduces this exact image.');
  } catch {
    toast('Copy the address bar to share this recipe.');
  }
}
$('#btnShare').onclick = share;
$('#btnUndo').onclick = () => undoRedo(-1);

// ---------- viewer input ------------------------------------------------------

const cv = /** @type {HTMLCanvasElement} */ ($('#gl'));
/** @type {Map<number,{x:number,y:number}>} */ const pointers = new Map();
let pinchDist = 0;
cv.addEventListener('pointerdown', (e) => {
  cv.setPointerCapture(e.pointerId);
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
  cv.classList.add('dragging');
  if (pointers.size === 2) { const [a, b] = [...pointers.values()]; pinchDist = Math.hypot(a.x - b.x, a.y - b.y); }
});
cv.addEventListener('pointermove', (e) => {
  const dpr = viewer.dpr, r = cv.getBoundingClientRect();
  const p = pointers.get(e.pointerId);
  if (p) {
    if (pointers.size === 1) viewer.panBy((e.clientX - p.x) * dpr, (e.clientY - p.y) * dpr);
    else if (pointers.size === 2) {
      const before = [...pointers.values()];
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
  } else if (e.pointerType === 'mouse') readout((e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
});
const up = (/** @type {PointerEvent} */ e) => { pointers.delete(e.pointerId); if (!pointers.size) cv.classList.remove('dragging'); pinchDist = 0; };
cv.addEventListener('pointerup', up);
cv.addEventListener('pointercancel', up);
cv.addEventListener('pointerleave', () => { if (info) $('#readout').textContent = '—'; });
cv.addEventListener('wheel', (e) => {
  e.preventDefault();
  const r = cv.getBoundingClientRect(), dpr = viewer.dpr;
  const dy = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaY;
  viewer.zoomAt(Math.exp(-dy * 0.0016), (e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
}, { passive: false });
cv.addEventListener('dblclick', (e) => {
  const r = cv.getBoundingClientRect(), dpr = viewer.dpr;
  viewer.zoomAt(e.shiftKey ? 0.5 : 2, (e.clientX - r.left) * dpr, (e.clientY - r.top) * dpr);
});
$('#zIn').onclick = () => viewer.zoomAt(1.5, cv.width / 2, cv.height / 2);
$('#zOut').onclick = () => viewer.zoomAt(1 / 1.5, cv.width / 2, cv.height / 2);
$('#zFit').onclick = () => viewer.fit();

let readSeq = 0, readTimer = 0;
/** @param {number} sx @param {number} sy */
function readout(sx, sy) {
  if (!info) return;
  const [ix, iy] = viewer.toImage(sx, sy).map(Math.floor);
  if (ix < 0 || iy < 0 || ix >= info.w || iy >= info.h) { $('#readout').textContent = '—'; return; }
  clearTimeout(readTimer);
  readTimer = setTimeout(async () => {
    const seq = ++readSeq;
    const r = await fetch(`/api/pixel/${encodeURIComponent(info.key)}?x=${ix}&y=${iy}`).catch(() => null);
    if (!r || !r.ok || seq !== readSeq) return;
    const p = await r.json();
    const sky = p.hasWcs ? `RA ${p.raStr}  Dec ${p.decStr}` : 'no sky coordinates';
    if (mode === 'geek') {
      const vals = p.values.map((/** @type {any} */ v) => `${v.filter} ${fmt(v.raw)}→${fmt(v.calibrated)}`).join('  ');
      $('#readout').textContent = `x ${ix} y ${iy}  ${vals}  ${sky}`;
    } else $('#readout').textContent = `${sky}`;
  }, 40);
}

viewer.onView = () => {
  if (!info) return;
  $('#zoomPct').textContent = Math.round((viewer.zoom / viewer.dpr) * 100) + '%';
  const g = viewer.gpuMs;
  $('#perf').textContent = isFinite(g) ? `gpu ${g.toFixed(2)} ms` : `cpu ${viewer.cpuMs.toFixed(2)} ms`;
};

// ---------- keyboard ----------------------------------------------------------

addEventListener('keydown', (e) => {
  const tgt = /** @type {HTMLElement} */ (e.target);
  if (tgt.matches('input[type=number], select, input[type=text]')) return;
  const mod = e.metaKey || e.ctrlKey;
  if (mod && e.key.toLowerCase() === 'z') { e.preventDefault(); undoRedo(e.shiftKey ? 1 : -1); return; }
  if (mod || e.altKey) return;
  const pan = 80 * viewer.dpr;
  /** @type {Record<string, () => void>} */
  const keys = {
    g: () => setMode(mode === 'guided' ? 'geek' : 'guided'),
    d: () => ($('#picker').hidden ? openPicker() : closeDrawers()),
    e: () => exportPNG(16),
    s: share,
    r: resetAuto,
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
    h: () => $('#app').classList.toggle('bare'),
    '?': () => { $('#keys').hidden = !$('#keys').hidden; },
    Escape: closeDrawers,
  };
  if (tgt.matches('input[type=range]') && e.key.startsWith('Arrow')) return;
  const fn = keys[e.key] || keys[e.key.toLowerCase()];
  if (fn) { e.preventDefault(); fn(); }
});

// ---------- start -------------------------------------------------------------

setMode(mode);
const fromHash = readHash();
const last = (() => { try { return JSON.parse(localStorage.getItem('last') || 'null'); } catch { return null; } })();
if (fromHash) load(fromHash.d, fromHash.g, fromHash.recipe);
else if (last) load(last.d, last.g);
else load('synth-nebula', 'mosaic');
addEventListener('hashchange', () => {
  const h = readHash();
  if (h && info && (h.d !== info.dataset.id || h.g !== info.region.id)) load(h.d, h.g, h.recipe);
});

// debugging hook (console): roman.viewer, roman.params, roman.info
Object.defineProperty(window, 'roman', { value: { viewer, get params() { return params; }, get info() { return info; } } });
