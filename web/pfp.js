// @ts-check
// Profile-picture maker: a picture seen through a telescope's mark (Roman's
// silver mirror or Webb's 18 gold ones), on a background color. Everything happens in
// the browser; nothing is uploaded. The download is square; the preview shows
// the circle most social sites cut it to.
import { SCOPES, scope } from './brand.js';

const SIZE = 1024;

/** Each mirror's metal, light to dark: Roman's silver, Webb's gold. @type {Record<string, string[]>} */
const METAL = { roman: ['#ffffff', '#c4cbd4', '#5a6370'], webb: ['#fbe7a1', '#e0ad4a', '#8f5a1d'] };

/** The mark's shapes, read from its SVG, as one path in 64-unit space. @param {string} url */
async function shapes(url) {
  const doc = new DOMParser().parseFromString(await (await fetch(url)).text(), 'image/svg+xml');
  const p = new Path2D();
  const g = doc.querySelector('g'); // the first group holds the segments
  g?.querySelectorAll('rect').forEach((r) => {
    const n = (/** @type {string} */ a) => Number(r.getAttribute(a) || 0);
    p.roundRect(n('x'), n('y'), n('width'), n('height'), n('rx'));
  });
  g?.querySelectorAll('path').forEach((q) => p.addPath(new Path2D(q.getAttribute('d') || '')));
  g?.querySelectorAll('polygon').forEach((q) => {
    const pts = (q.getAttribute('points') || '').trim().split(/\s+/).map((s) => s.split(',').map(Number));
    pts.forEach(([x, y], i) => (i ? p.lineTo(x, y) : p.moveTo(x, y)));
    p.closePath();
  });
  return p;
}

/** @param {HTMLElement} view @param {(msg: string) => void} toast */
export async function pfp(view, toast) {
  document.title = 'Profile picture · Roman';
  view.className = 'page';
  const st = { scope: scope(), bg: localStorage.getItem('pfp.bg') || '#07080a', zoom: 1, mark: 0.9, x: 0, y: 0, rim: true, round: true };
  view.innerHTML = `<div class="head"><h1>Profile picture</h1></div>
  <div class="pfp">
    <div class="pfp-stage"><canvas id="pc" width="${SIZE}" height="${SIZE}" aria-label="Preview"></canvas><div class="pfp-ring" id="ring"></div></div>
    <form class="pfp-side" id="pf" onsubmit="return false">
      <p class="dim">Your picture, seen through a telescope's mirrors. Nothing leaves this browser.</p>
      <label>Telescope</label>
      <div class="scopes" role="radiogroup" aria-label="Telescope">${Object.entries(SCOPES).map(([k, v]) => `<button type="button" role="radio" data-scope="${k}" aria-checked="${st.scope === k}"><img src="${v.icon}" alt="" width="40" height="40"><span>${v.name}</span></button>`).join('')}</div>
      <label for="pfile">Picture</label>
      <div class="pfp-row"><button type="button" class="pill ghost" id="pick">Choose a picture…</button><span class="faint" id="pname">none yet</span></div>
      <input type="file" id="pfile" accept="image/*" hidden>
      <label for="pbg">Background</label>
      <div class="pfp-row"><input type="color" id="pbg" value="${st.bg}"><span class="faint" id="pbgv">${st.bg}</span></div>
      <label for="pz">Zoom</label><input type="range" id="pz" min="1" max="4" step="0.01" value="1">
      <label for="pm">Mark size</label><input type="range" id="pm" min="0.6" max="1.25" step="0.01" value="${st.mark}">
      <label class="check"><input type="checkbox" id="prim" checked> Mirror edges</label>
      <label class="check"><input type="checkbox" id="pround" checked> Show the circle crop</label>
      <p class="faint small">Drag the picture to move it. Drop an image anywhere on the page.</p>
      <button type="button" class="pill wide" id="pdl">Download PNG · ${SIZE} × ${SIZE}</button>
    </form>
  </div>`;
  const cv = /** @type {HTMLCanvasElement} */ (view.querySelector('#pc'));
  const g = /** @type {CanvasRenderingContext2D} */ (cv.getContext('2d'));
  /** @type {Record<string, Path2D>} */ const paths = {};
  for (const [k, v] of Object.entries(SCOPES)) paths[k] = await shapes(v.icon);
  /** @type {ImageBitmap|null} */ let img = null;

  // start with the newest gallery picture, so the first view is not empty
  try {
    const j = await (await fetch('/api/feed?limit=1')).json();
    const p = j.posts?.[0];
    if (p?.img) { img = await createImageBitmap(await (await fetch(p.img)).blob()); $('#pname').textContent = `“${p.title}” by @${p.author}`; }
  } catch { /* stays empty */ }

  function $(/** @type {string} */ s) { return /** @type {any} */ (view.querySelector(s)); }
  function draw() {
    g.setTransform(1, 0, 0, 1, 0, 0);
    g.fillStyle = st.bg;
    g.fillRect(0, 0, SIZE, SIZE);
    const k = (SIZE / 64) * st.mark, o = SIZE / 2 - 32 * k; // mark scaled about the centre
    const path = paths[st.scope];
    g.save();
    g.setTransform(k, 0, 0, k, o, o);
    g.clip(path);
    g.setTransform(1, 0, 0, 1, 0, 0);
    if (img) {
      const s = Math.max(SIZE / img.width, SIZE / img.height) * st.zoom, w = img.width * s, h = img.height * s;
      g.drawImage(img, (SIZE - w) / 2 + st.x, (SIZE - h) / 2 + st.y, w, h);
    } else {
      const gr = g.createLinearGradient(160, 120, 860, 920);
      const [a, m, b] = METAL[st.scope] || METAL.roman;
      gr.addColorStop(0, a); gr.addColorStop(0.45, m); gr.addColorStop(1, b);
      g.fillStyle = gr; g.fillRect(0, 0, SIZE, SIZE);
    }
    g.restore();
    if (st.rim) {
      g.setTransform(k, 0, 0, k, o, o);
      g.strokeStyle = st.scope === 'webb' ? 'rgba(227,180,90,0.9)' : 'rgba(214,220,228,0.9)';
      g.lineWidth = 0.35;
      g.stroke(path);
      g.setTransform(1, 0, 0, 1, 0, 0);
    }
    $('#ring').hidden = !st.round;
  }
  draw();

  view.querySelectorAll('[data-scope]').forEach((b) => {
    /** @type {HTMLElement} */ (b).onclick = () => {
      st.scope = /** @type {HTMLElement} */ (b).dataset.scope || 'roman';
      view.querySelectorAll('[data-scope]').forEach((x) => x.setAttribute('aria-checked', String(x === b)));
      draw();
    };
  });
  /** @param {Blob} f @param {string} name */
  const useFile = async (f, name) => {
    try { img = await createImageBitmap(f); st.x = st.y = 0; st.zoom = 1; $('#pz').value = '1'; $('#pname').textContent = name; draw(); }
    catch { toast('Could not read that picture.'); }
  };
  $('#pick').onclick = () => $('#pfile').click();
  $('#pfile').onchange = () => { const f = $('#pfile').files?.[0]; if (f) useFile(f, f.name); };
  view.ondragover = (e) => { if (e.dataTransfer?.types.includes('Files')) e.preventDefault(); };
  view.ondrop = (e) => { const f = e.dataTransfer?.files?.[0]; if (f?.type.startsWith('image/')) { e.preventDefault(); useFile(f, f.name); } };
  $('#pbg').oninput = () => { st.bg = $('#pbg').value; $('#pbgv').textContent = st.bg; localStorage.setItem('pfp.bg', st.bg); draw(); };
  $('#pz').oninput = () => { st.zoom = Number($('#pz').value); draw(); };
  $('#pm').oninput = () => { st.mark = Number($('#pm').value); draw(); };
  $('#prim').onchange = () => { st.rim = $('#prim').checked; draw(); };
  $('#pround').onchange = () => { st.round = $('#pround').checked; draw(); };

  // drag to pan (pointer events cover mouse and touch)
  let drag = /** @type {{x:number, y:number}|null} */ (null);
  cv.onpointerdown = (e) => { drag = { x: e.clientX, y: e.clientY }; cv.setPointerCapture(e.pointerId); };
  cv.onpointermove = (e) => {
    if (!drag) return;
    const s = SIZE / cv.getBoundingClientRect().width;
    st.x += (e.clientX - drag.x) * s; st.y += (e.clientY - drag.y) * s;
    drag = { x: e.clientX, y: e.clientY };
    draw();
  };
  cv.onpointerup = cv.onpointercancel = () => { drag = null; };

  $('#pdl').onclick = () => cv.toBlob((b) => {
    if (!b) return;
    const a = document.createElement('a');
    a.href = URL.createObjectURL(b);
    a.download = `roman-pfp-${st.scope}.png`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }, 'image/png');
}
