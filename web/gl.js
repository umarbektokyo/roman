// @ts-check
// WebGL2 tile renderer. The fragment shader is the GPU twin of
// core/pipeline/render.go: change both together.

const MAXC = 8;

const VS = `#version 300 es
in vec2 aPos;
uniform vec4 uRect;     // tile rect in full-res image px (x, y, w, h)
uniform vec2 uUVScale;  // part of the 512² texture that holds image
uniform vec2 uCenter;   // image px at canvas center
uniform float uZoom;    // device px per image px
uniform vec2 uCanvas;   // device px
out vec2 vUV;
out vec2 vImg;
void main() {
  vUV = aPos * uUVScale;
  vec2 p = uRect.xy + aPos * uRect.zw;
  vImg = p;
  vec2 d = (p - uCenter) * uZoom / (uCanvas * 0.5);
  gl_Position = vec4(d.x, -d.y, 0.0, 1.0);
}`;

const FS = `#version 300 es
precision highp float;
precision highp sampler2DArray;
uniform sampler2DArray uTex;
uniform sampler2DArray uTexS;    // starless layer (same tile), used when uStars > 0
uniform int uN;
uniform float uBlack[${MAXC}];
uniform float uWhite[${MAXC}];
uniform float uSigma[${MAXC}];
uniform vec3 uW[${MAXC}];
uniform vec3 uBg[${MAXC}];
uniform bool uQ;                 // 8-bit asinh-coded tiles (see pipeline.Tile8)
uniform float uQLo[${MAXC}];
uniform float uQK[${MAXC}];
uniform float uQA[${MAXC}];
uniform float uShadow, uVig, uStars, uSharp, uWarm, uSkyK;
uniform bool uStSat, uStSh, uStVg, uStSp, uStWm;
uniform vec4 uFrame;             // output frame in image px: vignette is centered on it
uniform float uExpo, uSoft, uSat, uHL, uDenoise, uTexel;
uniform vec2 uUVMax;            // last valid texel center: no bleeding into padding
uniform int uStretch;            // 0 asinh, 1 log, 2 sqrt, 3 linear
uniform bool uPreserve, uStStretch, uStHL, uStBg, uStDn;
uniform vec3 uGap;
in vec2 vUV;
in vec2 vImg;
out vec4 o;

float stretchFn(float x) {
  if (uStretch == 0) { float b = max(uSoft, 1e-6); return asinh(x / b) / asinh(1.0 / b); }
  if (uStretch == 1) { float a = 1.0 / max(uSoft, 1e-6); return log(1.0 + a * max(x, 0.0)) / log(1.0 + a); }
  if (uStretch == 2) return sqrt(max(x, 0.0));
  return x;
}

float decode(float s, int c) {
  if (!uQ) return s;
  float code = s * 255.0;
  if (code < 0.5) return -65504.0;  // gap
  return uQLo[c] + uQK[c] * sinh((code - 1.0) / 254.0 * uQA[c]);
}
float fetchRaw(vec2 uv, int c) { return decode(texture(uTex, vec3(uv, float(c))).r, c); }
float fetchStarless(vec2 uv, int c) { return decode(texture(uTexS, vec3(uv, float(c))).r, c); }

void main() {
  vec3 rgb = vec3(0.0);
  for (int c = 0; c < ${MAXC}; c++) {
    if (c >= uN) break;
    vec2 uv = min(vUV, uUVMax);
    float raw = fetchRaw(uv, c);
    if (raw < -1e4) { o = vec4(uGap, 1.0); return; } // gap marker (see pipeline.GapValue)
    bool dnOn = uStDn && uDenoise > 0.0, spOn = uStSp && uSharp > 0.0;
    if (dnOn || spOn) {
      float sum = 0.0, cnt = 0.0;
      for (int dy = -1; dy <= 1; dy++) for (int dx = -1; dx <= 1; dx++) {
        float v = fetchRaw(min(uv + vec2(float(dx), float(dy)) * uTexel, uUVMax), c);
        if (v > -1e4) { sum += v; cnt += 1.0; }
      }
      float mean = sum / cnt;
      float snr = (mean - uBlack[c]) / (max(uSigma[c], 1e-12) * 6.0);
      float sig = smoothstep(0.3, 1.5, snr), r0 = raw;
      if (dnOn) raw += (mean - r0) * uDenoise * (1.0 - sig);  // smooth where faint
      if (spOn) raw += (r0 - mean) * uSharp * 1.5 * sig;      // sharpen where there is signal
    }
    if (uStars > 0.0) { float sl = fetchStarless(uv, c); raw = sl + (1.0 - uStars) * (raw - sl); }
    if (!uStBg) raw += uBg[c].x + uBg[c].y * vImg.x + uBg[c].z * vImg.y;
    float v = ((raw - uBlack[c]) / (uWhite[c] - uBlack[c]) * uExpo - uSkyK) / (1.0 - uSkyK);
    rgb += uW[c] * v;
  }
  if (uStWm && uWarm != 0.0) { rgb.r *= 1.0 + 0.3 * uWarm; rgb.b *= 1.0 - 0.3 * uWarm; }
  if (uStStretch) {
    if (uPreserve) {
      float I = (rgb.r + rgb.g + rgb.b) / 3.0;
      rgb = I > 1e-9 ? rgb * (stretchFn(I) / I) : vec3(0.0);
    } else {
      rgb = vec3(stretchFn(rgb.r), stretchFn(rgb.g), stretchFn(rgb.b));
    }
  }
  rgb = max(rgb, 0.0);
  if (uStSat) {
    float L = dot(rgb, vec3(0.2126, 0.7152, 0.0722));
    rgb = max(L + uSat * (rgb - L), 0.0);
  }
  if (uStSh && uShadow != 0.0) {
    vec3 y = min(rgb, 1.0);
    rgb += uShadow * 0.9 * y * (1.0 - y) * (1.0 - y);
  }
  float m = max(rgb.r, max(rgb.g, rgb.b));
  if (uStHL && uHL > 0.0) {
    float knee = 1.0 - 0.7 * uHL;
    if (m > knee) {
      float mm = knee + (1.0 - knee) * tanh((m - knee) / (1.0 - knee));
      rgb *= mm / m;
      m = mm;
    }
  }
  if (m > 1.0) rgb /= m;
  if (uStVg && uVig > 0.0) {
    vec2 q = (vImg - (uFrame.xy + uFrame.zw * 0.5)) / (uFrame.zw * 0.5);
    rgb *= 1.0 - uVig * smoothstep(0.25, 1.0, length(q) / sqrt(2.0));
  }
  o = vec4(rgb, 1.0);
}`;

/** Same as core/color.HueRGB. @param {number} h */
export function hueRGB(h) {
  if (h < 0) return [1, 1, 1];
  const hh = (((h % 360) + 360) % 360) / 60;
  const f = (/** @type {number} */ n) => { const k = (n + hh) % 6; return 1 - Math.max(0, Math.min(k, 4 - k, 1)); };
  return [f(5), f(3), f(1)];
}

/** Same as core/color.Weights. @param {number[]} hues @param {boolean[]} on */
export function weights(hues, on) {
  const w = hues.map((h, i) => (on[i] ? hueRGB(h) : [0, 0, 0]));
  const s = [0, 1, 2].map((k) => w.reduce((a, r) => a + r[k], 0));
  return w.map((r) => r.map((v, k) => (s[k] > 0 ? v / s[k] : 0)));
}

/**
 * @typedef {{z:number,w:number,h:number}} LevelInfo
 * @typedef {{key:string,w:number,h:number,channels:{filter:string}[],levels:LevelInfo[],tileSize:number,scales:number[],stats:any[]}} FrameInfo
 * @typedef {{tex:WebGLTexture|null, state:'loading'|'ready'|'error', used:number, z:number, x:number, y:number, layer:string, tries?:number, retryAt?:number}} Tile
 */

export class Viewer {
  /** @param {HTMLCanvasElement} canvas */
  constructor(canvas) {
    this.canvas = canvas;
    const gl = canvas.getContext('webgl2', { antialias: false, premultipliedAlpha: false, preserveDrawingBuffer: false });
    if (!gl) throw new Error('WebGL2 is not available in this browser.');
    this.gl = gl;
    this.prog = this.#program(VS, FS);
    /** @type {Record<string, WebGLUniformLocation|null>} */
    this.loc = {};
    const names = ['uRect', 'uUVScale', 'uCenter', 'uZoom', 'uCanvas', 'uTex', 'uN', 'uBlack', 'uWhite', 'uSigma', 'uW', 'uBg',
      'uUVMax', 'uQ', 'uQLo', 'uQK', 'uQA', 'uShadow', 'uVig', 'uFrame', 'uExpo', 'uSoft', 'uSat', 'uHL', 'uDenoise', 'uTexel', 'uStretch', 'uPreserve', 'uStStretch', 'uStHL', 'uStBg', 'uStDn', 'uGap',
      'uTexS', 'uStars', 'uSharp', 'uWarm', 'uSkyK', 'uStSat', 'uStSh', 'uStVg', 'uStSp', 'uStWm'];
    for (const n of names) this.loc[n] = gl.getUniformLocation(this.prog, n);
    const vao = gl.createVertexArray();
    gl.bindVertexArray(vao);
    const buf = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([0, 0, 1, 0, 0, 1, 1, 1]), gl.STATIC_DRAW);
    const a = gl.getAttribLocation(this.prog, 'aPos');
    gl.enableVertexAttribArray(a);
    gl.vertexAttribPointer(a, 2, gl.FLOAT, false, 0, 0);
    this.vao = vao;
    this.timer = gl.getExtension('EXT_disjoint_timer_query_webgl2');
    /** @type {WebGLQuery|null} */ this.query = null;
    this.gpuMs = NaN;
    this.cpuMs = NaN;

    /** @type {FrameInfo|null} */ this.info = null;
    /** @type {Map<string, Tile>} */ this.tiles = new Map();
    this.maxTiles = matchMedia('(pointer: coarse)').matches ? 28 : 72;
    this.inflight = 0;
    this.bytes = 0; // tile bytes received (after decompression) for this frame
    /** @type {string[]} */ this.queue = [];
    this.abort = new AbortController();
    this.center = [0, 0];
    this.zoom = 1;
    /** @type {any} */ this.u = null;
    this.gap = [0.0196, 0.0196, 0.0235]; // = --bg: gaps vanish, the image floats
    /** 8-bit tiles: about 4× less to download (gzipped), for phones and slow links */
    this.q8 = false;
    this.frameCount = 0;
    /** CSS px covered by floating UI (left, top, right, bottom); fit() avoids it */
    this.inset = [0, 0, 0, 0];
    /** true until the user pans or zooms; a resize then re-fits */
    this.fitted = false;
    /** @type {() => void} */ this.onView = () => {};
    /** Called once when the server no longer holds this frame (410); call resume() when it does again. */
    /** @type {() => void} */ this.onGone = () => {};
    /** true while the server has dropped the frame: no tile requests until resume() */
    this.gone = false;
    this.raf = 0;
    new ResizeObserver(() => this.#resize()).observe(canvas);
    this.#resize();
  }

  /** @param {string} vs @param {string} fs */
  #program(vs, fs) {
    const gl = this.gl;
    const mk = (/** @type {number} */ type, /** @type {string} */ src) => {
      const s = /** @type {WebGLShader} */ (gl.createShader(type));
      gl.shaderSource(s, src);
      gl.compileShader(s);
      if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(s) || 'shader');
      return s;
    };
    const p = /** @type {WebGLProgram} */ (gl.createProgram());
    gl.attachShader(p, mk(gl.VERTEX_SHADER, vs));
    gl.attachShader(p, mk(gl.FRAGMENT_SHADER, fs));
    gl.linkProgram(p);
    if (!gl.getProgramParameter(p, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(p) || 'link');
    return p;
  }

  #resize() {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const r = this.canvas.getBoundingClientRect();
    const w = Math.max(1, Math.round(r.width * dpr)), h = Math.max(1, Math.round(r.height * dpr));
    if (this.canvas.width !== w || this.canvas.height !== h) {
      const had = this.canvas.width > 1;
      this.canvas.width = w;
      this.canvas.height = h;
      if ((!had || this.fitted) && this.info) this.fit();
      this.request();
    }
  }

  get dpr() { return this.canvas.width / Math.max(1, this.canvas.getBoundingClientRect().width); }

  /** @param {FrameInfo} info */
  setFrame(info) {
    this.abort.abort();
    this.abort = new AbortController();
    for (const t of this.tiles.values()) if (t.tex) this.gl.deleteTexture(t.tex);
    this.tiles.clear();
    this.queue = [];
    this.bytes = 0;
    this.gone = false;
    this.reopened = 0;
    this.info = info;
    this.fit();
  }

  /**
   * Same frame, new pixels (more visits stacked): drop every tile and load
   * them again from the new info, keeping the view.
   * @param {FrameInfo} info
   */
  replace(info) {
    this.abort.abort();
    this.abort = new AbortController();
    for (const t of this.tiles.values()) if (t.tex) this.gl.deleteTexture(t.tex);
    this.tiles.clear();
    this.queue = [];
    this.bytes = 0;
    this.gone = false;
    this.reopened = (this.reopened || 0) + 1; // new tile URLs: the browser holds the old tiles
    this.info = info;
    this.request();
  }

  /** The server holds the frame again (maybe under a new epoch): retry what failed. @param {FrameInfo} [info] */
  resume(info) {
    if (info && this.info && info.key === this.info.key) this.info.epoch = info.epoch;
    this.gone = false;
    this.reopened = (this.reopened || 0) + 1; // new tile URLs: the browser may hold the 410s
    for (const [k, t] of this.tiles) if (t.state !== 'ready') this.tiles.delete(k);
    this.queue = this.queue.filter((k) => this.tiles.has(k));
    this.request();
  }

  /** Uniform values derived from params; see app.js toUniforms. @param {any} u */
  setUniforms(u) { this.u = u; this.request(); }

  fit() {
    if (!this.info) return;
    const d = this.dpr, [l, t, r, b] = this.inset.map((v) => v * d);
    let cw = this.canvas.width - l - r, ch = this.canvas.height - t - b;
    if (cw < this.canvas.width * 0.4 || ch < this.canvas.height * 0.4) { cw = this.canvas.width; ch = this.canvas.height; }
    this.zoom = Math.min(cw / this.info.w, ch / this.info.h) * 0.94;
    // put the image centre in the middle of the free area
    const fx = cw === this.canvas.width ? this.canvas.width / 2 : l + cw / 2;
    const fy = ch === this.canvas.height ? this.canvas.height / 2 : t + ch / 2;
    this.center = [this.info.w / 2 - (fx - this.canvas.width / 2) / this.zoom, this.info.h / 2 - (fy - this.canvas.height / 2) / this.zoom];
    this.fitted = true;
    this.request();
  }

  /** zoom so one image pixel is one screen (CSS) pixel */
  oneToOne() { this.zoomAt(this.dpr / this.zoom, this.canvas.width / 2, this.canvas.height / 2); }

  /** @param {number} f @param {number} sx device px @param {number} sy */
  zoomAt(f, sx, sy) {
    if (!this.info) return;
    const [ix, iy] = this.toImage(sx, sy);
    const minZ = Math.min(this.canvas.width / this.info.w, this.canvas.height / this.info.h) * 0.25;
    this.zoom = Math.min(Math.max(this.zoom * f, minZ), 32 * this.dpr);
    this.fitted = false;
    this.center = [ix - (sx - this.canvas.width / 2) / this.zoom, iy - (sy - this.canvas.height / 2) / this.zoom];
    this.request();
  }

  /** @param {number} dx device px @param {number} dy */
  panBy(dx, dy) {
    this.center = [this.center[0] - dx / this.zoom, this.center[1] - dy / this.zoom];
    if (dx || dy) this.fitted = false;
    if (this.info) { // keep some of the image on screen
      this.center[0] = Math.min(Math.max(this.center[0], 0), this.info.w);
      this.center[1] = Math.min(Math.max(this.center[1], 0), this.info.h);
    }
    this.request();
  }

  /** device px → full-res image px. @param {number} sx @param {number} sy */
  toImage(sx, sy) {
    return [this.center[0] + (sx - this.canvas.width / 2) / this.zoom, this.center[1] + (sy - this.canvas.height / 2) / this.zoom];
  }

  request() {
    if (!this.raf) this.raf = requestAnimationFrame(() => { this.raf = 0; this.draw(); });
  }

  #level() {
    if (!this.info) return 0;
    const z = Math.floor(Math.log2(1 / this.zoom));
    return Math.min(Math.max(z, 0), this.info.levels.length - 1);
  }

  /** @param {number} z */
  #visible(z) {
    const info = /** @type {FrameInfo} */ (this.info);
    const s = info.tileSize * 2 ** z;
    const [x0, y0] = this.toImage(0, 0);
    const [x1, y1] = this.toImage(this.canvas.width, this.canvas.height);
    const L = info.levels[z];
    const nx = Math.ceil(L.w / info.tileSize), ny = Math.ceil(L.h / info.tileSize);
    const out = [];
    for (let ty = Math.max(0, Math.floor(y0 / s)); ty <= Math.min(ny - 1, Math.floor(y1 / s)); ty++)
      for (let tx = Math.max(0, Math.floor(x0 / s)); tx <= Math.min(nx - 1, Math.floor(x1 / s)); tx++) out.push([tx, ty]);
    // load center tiles first
    const cx = this.center[0] / s, cy = this.center[1] / s;
    out.sort((a, b) => Math.hypot(a[0] + 0.5 - cx, a[1] + 0.5 - cy) - Math.hypot(b[0] + 0.5 - cx, b[1] + 0.5 - cy));
    return out;
  }

  /** @param {number} z @param {number} x @param {number} y @param {string} [layer] '' or 's' (starless) */
  #want(z, x, y, layer = '') {
    const k = `${layer}${z}/${x}/${y}`;
    const t = this.tiles.get(k);
    if (t && t.state === 'error' && !this.gone && performance.now() >= (t.retryAt || 0)) {
      t.state = 'loading'; // failed before: try again, with backoff
      this.queue.push(k);
      this.#pump();
    }
    if (t) { t.used = this.frameCount; return t; }
    this.tiles.set(k, { tex: null, state: 'loading', used: this.frameCount, z, x, y, layer });
    this.queue.push(k);
    this.#pump();
    return null;
  }

  #pump() {
    while (this.inflight < 6 && this.queue.length && !this.gone) {
      const k = /** @type {string} */ (this.queue.shift());
      const t = this.tiles.get(k);
      if (!t || !this.info) continue;
      // zoomed or panned past it before its turn came: drop it, so the tiles on
      // screen now are not stuck behind a queue of ones nobody sees
      if (t.used < this.frameCount - 1) { this.tiles.delete(k); continue; }
      this.inflight++;
      const info = this.info;
      const signal = this.abort.signal;
      const q8 = this.q8;
      const qs = new URLSearchParams();
      if (q8) qs.set('q', '8');
      if (t.layer) qs.set('layer', t.layer);
      if (info.epoch) qs.set('e', String(info.epoch));
      if (this.reopened) qs.set('r', String(this.reopened));
      fetch(`/api/tile/${encodeURIComponent(info.key)}/${t.z}/${t.x}/${t.y}?${qs}`, { signal })
        .then((r) => {
          if (r.status === 410 && this.info === info) { // the server let the frame go (memory, restart)
            t.state = 'error';
            if (!this.gone) { this.gone = true; this.onGone(); }
            throw Object.assign(new Error('gone'), { name: 'AbortError' });
          }
          if (!r.ok) throw new Error(`tile ${r.status}`);
          return r.arrayBuffer();
        })
        .then((buf) => {
          if (this.info !== info) return;
          const gl = this.gl;
          const n = info.channels.length;
          const tex = gl.createTexture();
          gl.bindTexture(gl.TEXTURE_2D_ARRAY, tex);
          gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
          gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_MAG_FILTER, this.zoom > 3 ? gl.NEAREST : gl.LINEAR);
          gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
          gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
          if (q8) {
            gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);
            gl.texImage3D(gl.TEXTURE_2D_ARRAY, 0, gl.R8, info.tileSize, info.tileSize, n, 0, gl.RED, gl.UNSIGNED_BYTE, new Uint8Array(buf));
          } else {
            gl.pixelStorei(gl.UNPACK_ALIGNMENT, 2);
            gl.texImage3D(gl.TEXTURE_2D_ARRAY, 0, gl.R16F, info.tileSize, info.tileSize, n, 0, gl.RED, gl.HALF_FLOAT, new Uint16Array(buf));
          }
          this.bytes += buf.byteLength;
          t.tex = tex;
          t.state = 'ready';
          this.#evict();
          this.request();
        })
        .catch((e) => {
          if (e.name === 'AbortError') return;
          t.state = 'error';
          t.tries = (t.tries || 0) + 1;
          t.retryAt = performance.now() + Math.min(30000, 1000 * 2 ** t.tries);
          setTimeout(() => this.request(), Math.min(30000, 1000 * 2 ** t.tries) + 50);
        })
        .finally(() => { this.inflight--; this.#pump(); });
    }
  }

  #evict() {
    if (this.tiles.size <= this.maxTiles) return;
    const top = this.info ? this.info.levels.length - 1 : 0;
    // never what is on screen now: on a big screen the visible tiles alone can
    // pass the cap, and evicting them showed the coarsest level until reload
    const now = this.frameCount;
    const old = [...this.tiles.entries()].filter(([, t]) => t.state === 'ready' && t.z !== top && t.used < now - 1).sort((a, b) => a[1].used - b[1].used);
    for (const [k, t] of old.slice(0, this.tiles.size - this.maxTiles)) {
      if (t.tex) this.gl.deleteTexture(t.tex);
      this.tiles.delete(k);
    }
  }

  /** 'loading' tiles count, for the status bar */
  get pending() { return this.queue.length + this.inflight; }

  draw() {
    const gl = this.gl;
    const t0 = performance.now();
    this.frameCount++;
    gl.viewport(0, 0, this.canvas.width, this.canvas.height);
    gl.clearColor(this.gap[0], this.gap[1], this.gap[2], 1);
    gl.clear(gl.COLOR_BUFFER_BIT);
    const info = this.info, u = this.u;
    if (!info || !u) return;
    if (this.timer && !this.query) {
      this.query = gl.createQuery();
      gl.beginQuery(this.timer.TIME_ELAPSED_EXT, this.query);
    }
    gl.useProgram(this.prog);
    gl.bindVertexArray(this.vao);
    const L = this.loc;
    gl.uniform2f(L.uCenter, this.center[0], this.center[1]);
    gl.uniform1f(L.uZoom, this.zoom);
    gl.uniform2f(L.uCanvas, this.canvas.width, this.canvas.height);
    gl.uniform1i(L.uTex, 0);
    gl.uniform1i(L.uN, info.channels.length);
    gl.uniform1fv(L.uBlack, u.black);
    gl.uniform1fv(L.uWhite, u.white);
    gl.uniform3fv(L.uW, u.w.flat());
    gl.uniform3fv(L.uBg, u.bg.flat());
    gl.uniform1f(L.uExpo, u.expo);
    gl.uniform1f(L.uSoft, u.soft);
    gl.uniform1f(L.uSat, u.sat);
    gl.uniform1f(L.uHL, u.hl);
    gl.uniform1f(L.uDenoise, u.dn);
    gl.uniform1f(L.uTexel, 1 / info.tileSize);
    gl.uniform1i(L.uStretch, u.stretch);
    gl.uniform1i(L.uPreserve, u.preserve ? 1 : 0);
    gl.uniform1i(L.uStStretch, u.stages.st ? 1 : 0);
    gl.uniform1i(L.uStHL, u.stages.hl ? 1 : 0);
    gl.uniform1i(L.uStBg, u.stages.bg ? 1 : 0);
    gl.uniform1i(L.uStDn, u.stages.dn ? 1 : 0);
    gl.uniform3f(L.uGap, this.gap[0], this.gap[1], this.gap[2]);
    gl.uniform1f(L.uShadow, u.sh);
    gl.uniform1f(L.uVig, u.vig);
    gl.uniform4f(L.uFrame, u.frame[0], u.frame[1], u.frame[2], u.frame[3]);
    gl.uniform1i(L.uQ, this.q8 ? 1 : 0);
    gl.uniform1i(L.uTexS, 1);
    const st = u.stages;
    const stars = st.sr === false ? 0 : u.sr || 0;
    gl.uniform1f(L.uSharp, u.shp || 0);
    gl.uniform1f(L.uWarm, u.tmp || 0);
    gl.uniform1f(L.uSkyK, 0.03 * (u.sky || 0));
    gl.uniform1i(L.uStSat, st.sa === false ? 0 : 1);
    gl.uniform1i(L.uStSh, st.sh === false ? 0 : 1);
    gl.uniform1i(L.uStVg, st.vg === false ? 0 : 1);
    gl.uniform1i(L.uStSp, st.sp === false ? 0 : 1);
    gl.uniform1i(L.uStWm, st.wm === false ? 0 : 1);
    if (this.q8 && u.q) {
      gl.uniform1fv(L.uQLo, u.q.lo);
      gl.uniform1fv(L.uQK, u.q.k);
      gl.uniform1fv(L.uQA, u.q.a);
    }

    const want = this.#level();
    const top = info.levels.length - 1;
    // coarse to fine, so finer tiles cover coarse ones as they arrive
    for (let z = top; z >= want; z--) {
      const sigmaScale = 0.5 ** z; // averaging 2^z × 2^z pixels lowers noise
      gl.uniform1fv(L.uSigma, u.sigma.map((/** @type {number} */ s) => s * sigmaScale));
      for (const [tx, ty] of this.#visible(z)) {
        const t = z === want || z === top ? this.#want(z, tx, ty) : this.tiles.get(`${z}/${tx}/${ty}`);
        if (!t || t.state !== 'ready') continue;
        t.used = this.frameCount;
        let sr = 0;
        if (stars > 0) {
          const ts2 = z === want || z === top ? this.#want(z, tx, ty, 's') : this.tiles.get(`s${z}/${tx}/${ty}`);
          if (ts2 && ts2.state === 'ready') {
            ts2.used = this.frameCount;
            gl.activeTexture(gl.TEXTURE1);
            gl.bindTexture(gl.TEXTURE_2D_ARRAY, ts2.tex);
            gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_MAG_FILTER, this.zoom / this.dpr > 3 ? gl.NEAREST : gl.LINEAR);
            sr = stars;
          }
        }
        gl.uniform1f(L.uStars, sr);
        const Lv = info.levels[z];
        const s = 2 ** z, ts = info.tileSize;
        const pw = Math.min(ts, Lv.w - tx * ts), ph = Math.min(ts, Lv.h - ty * ts);
        gl.activeTexture(gl.TEXTURE0);
        gl.bindTexture(gl.TEXTURE_2D_ARRAY, t.tex);
        gl.texParameteri(gl.TEXTURE_2D_ARRAY, gl.TEXTURE_MAG_FILTER, this.zoom / this.dpr > 3 ? gl.NEAREST : gl.LINEAR);
        gl.uniform4f(L.uRect, tx * ts * s, ty * ts * s, pw * s, ph * s);
        gl.uniform2f(L.uUVScale, pw / ts, ph / ts);
        gl.uniform2f(L.uUVMax, (pw - 0.5) / ts, (ph - 0.5) / ts);
        gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
      }
    }
    if (this.query && this.timer) {
      gl.endQuery(this.timer.TIME_ELAPSED_EXT);
      const q = this.query;
      const poll = () => {
        if (!this.timer) return;
        if (gl.getQueryParameter(q, gl.QUERY_RESULT_AVAILABLE)) {
          if (!gl.getParameter(this.timer.GPU_DISJOINT_EXT)) this.gpuMs = gl.getQueryParameter(q, gl.QUERY_RESULT) / 1e6;
          gl.deleteQuery(q);
          this.query = null;
        } else requestAnimationFrame(poll);
      };
      requestAnimationFrame(poll);
    }
    this.cpuMs = performance.now() - t0;
    this.onView();
  }
}
