// @ts-check
// First-open intro: develops the raw data into the image in four steps, using
// the real frame and the real pipeline (only the parameters move). Under 20 s,
// skippable (button, Esc, Enter), never shown with prefers-reduced-motion.

const clone = (/** @type {any} */ o) => JSON.parse(JSON.stringify(o));
const ease = (/** @type {number} */ t) => 1 - (1 - Math.min(Math.max(t, 0), 1)) ** 3;
const lerp = (/** @type {number} */ a, /** @type {number} */ b, /** @type {number} */ t) => a + (b - a) * t;
const loglerp = (/** @type {number} */ a, /** @type {number} */ b, /** @type {number} */ t) => Math.exp(lerp(Math.log(a), Math.log(b), t));

// phase boundaries in seconds after the data is ready
const A = 3.5, B = 6.5, C = 11, D = 13;
const MIN_TITLE = 2.2; // the title card stays at least this long

export class Intro {
  /**
   * @param {import('./gl.js').Viewer} viewer
   * @param {(seen: boolean) => void} onDone called once; seen is false when aborted by a load failure
   */
  constructor(viewer, onDone) {
    this.viewer = viewer;
    this.onDone = onDone;
    this.t0 = performance.now();
    this.done = false;
    /** @type {any} */ this.info = null;
    this.nudge = 0; // seconds the user skipped ahead in phase A by dragging up
    const el = document.createElement('div');
    el.id = 'intro';
    el.innerHTML = `
      <div class="i-title">
        <p class="i-kicker">Nancy Grace Roman Space Telescope</p>
        <p class="i-sub num">2.4 m mirror · 300 megapixels · 0.11″ per pixel</p>
        <div class="i-meter"><div></div></div>
      </div>
      <div class="i-cap"><p class="i-line"></p><p class="i-warn"></p><div class="i-eq"></div></div>
      <button class="text i-skip" type="button">skip →</button>`;
    document.getElementById('app')?.append(el);
    this.el = el;
    /** @param {string} s @returns {any} */
    this.q = (s) => el.querySelector(s);
    this.q('.i-skip').onclick = () => this.skip();
    // drag upward (or scroll) during the raw phase to stretch it yourself
    let y0 = -1;
    el.addEventListener('pointerdown', (e) => { y0 = e.clientY; });
    el.addEventListener('pointermove', (e) => { if (y0 >= 0) { this.pull((y0 - e.clientY) / 120); y0 = e.clientY; } });
    el.addEventListener('pointerup', () => { y0 = -1; });
    el.addEventListener('wheel', (e) => { e.preventDefault(); this.pull(-e.deltaY / 300); }, { passive: false });
    requestAnimationFrame(() => el.classList.add('on'));
  }

  /** loading progress from the server @param {number} frac @param {string} [_stage] */
  progress(frac, _stage) { this.q('.i-meter div').style.width = (frac * 100).toFixed(1) + '%'; }

  /** @param {number} d */
  pull(d) {
    if (!this.info || d <= 0) return;
    const t = this.elapsed();
    if (t < A) this.nudge += d * 1.2; // move time forward toward the stretch
  }

  elapsed() { return this.readyAt ? (performance.now() - this.readyAt) / 1000 + this.nudge : 0; }

  /**
   * The frame is loaded: run the develop sequence.
   * @param {any} info @param {any} params the recipe to end on @param {(p:any)=>any} toUniforms
   */
  ready(info, params, toUniforms) {
    this.info = info;
    this.params = params;
    this.toUniforms = toUniforms;
    this.q('.i-meter div').style.width = '100%';
    if (info.prestretched) { this.finish(); return; } // press images are already developed
    const wait = Math.max(0, MIN_TITLE - (performance.now() - this.t0) / 1000);
    this.viewer.fit();
    // keep the screen black under the title card
    this.viewer.setUniforms(toUniforms(this.at(0)));
    setTimeout(() => {
      if (this.done) return;
      this.readyAt = performance.now();
      this.el.classList.add('run');
      this.q('.i-warn').textContent = info.dataset.synthetic ? 'synthetic stand-in · real Roman data isn’t public yet' : '';
      this.tick();
    }, wait * 1000);
  }

  /** parameters at time t (seconds since the sequence started) @param {number} t */
  at(t) {
    const P = this.params, info = this.info;
    const p = clone(P);
    delete p.crop;
    p.vig = 0;
    p.sh = 0;
    const order = info.channels.map((/** @type {any} */ _, /** @type {number} */ i) => i)
      .sort((/** @type {number} */ a, /** @type {number} */ b) => info.channels[a].wavelengthUm - info.channels[b].wavelengthUm);
    const rawWhite = info.stats.map((/** @type {any} */ s) => Math.max(s.max, 1e-12));
    // A: linear, white at the brightest pixel, grey. Most of it is black.
    // B: white falls to the auto level and the asinh curve bends in.
    const b = ease((t - A) / (B - A));
    p.ch.forEach((/** @type {any} */ c, /** @type {number} */ i) => {
      const w0 = Math.max(rawWhite[i], P.ch[i].w * 1.0001);
      c.w = loglerp(w0, P.ch[i].w, b);
      c.b = lerp(Math.min(P.ch[i].b, info.stats[i].median), P.ch[i].b, b);
    });
    p.st = 'asinh';
    p.soft = loglerp(1, P.soft, b);
    p.ex = lerp(0, P.ex, b);
    // C: filters arrive one by one, each with its color
    const cT = (t - B) / (C - B);
    p.stg = { ...P.stg, co: t >= B };
    const n = order.length;
    order.forEach((/** @type {number} */ ci, /** @type {number} */ rank) => {
      p.ch[ci].on = t < B ? P.ch[ci].on : cT >= rank / n && P.ch[ci].on;
    });
    if (t >= B && !order.some((/** @type {number} */ ci) => p.ch[ci].on)) p.ch[order[0]].on = true;
    p.sat = t < B ? 0 : lerp(0.4, P.sat, ease(cT));
    // D: denoise and the star knee settle; then hand over
    const d = ease((t - C) / (D - C));
    p.dn = lerp(0, P.dn, d);
    p.hl = lerp(0, P.hl, d);
    return p;
  }

  tick() {
    if (this.done) return;
    const t = this.elapsed();
    const p = this.at(t);
    this.viewer.setUniforms(this.toUniforms(p));
    const line = this.q('.i-line'), eq = this.q('.i-eq');
    const info = this.info;
    let text, eqHTML = '';
    if (t < A) {
      text = 'This is what Roman recorded: light counts, shown as they are. Almost everything is too faint to see.';
      eqHTML = '<span class="hint">drag upward to stretch ↑</span>';
    } else if (t < B) {
      text = 'Stretch the faint end. The same pixels, on a curve that gives dim light room.';
      eqHTML = `<i>y</i> = asinh(<i>x</i>/<i>β</i>) / asinh(1/<i>β</i>) <span class="v">β = ${p.soft < 0.01 ? p.soft.toExponential(1) : p.soft.toFixed(3)}</span>`;
    } else if (t < C) {
      const lam = info.channels.map((/** @type {any} */ c) => c.wavelengthUm).filter(Boolean);
      const range = lam.length ? `${Math.min(...lam).toFixed(2)}–${Math.max(...lam).toFixed(2)} µm` : '';
      text = `${info.channels.length} filter${info.channels.length > 1 ? 's' : ''}${range ? ', ' + range : ''}: infrared, invisible to us. Shortest becomes blue, longest red.`;
      eqHTML = info.channels.map((/** @type {any} */ c, /** @type {number} */ i) =>
        `<span class="f ${p.ch[i].on ? 'on' : ''}">${c.filter}</span>`).join(' ');
    } else if (t < D) {
      text = 'Yours to shape.';
    } else { this.finish(); return; }
    if (line.textContent !== text) line.textContent = text;
    if (eq.innerHTML !== eqHTML) eq.innerHTML = eqHTML;
    requestAnimationFrame(() => this.tick());
  }

  skip() { this.finish(); }

  /** loading failed: get out of the way, but show the intro next time */
  abort() { this.finish(false); }

  finish(seen = true) {
    if (this.done) return;
    this.done = true;
    this.el.classList.remove('on');
    setTimeout(() => this.el.remove(), 400);
    this.onDone(seen);
  }
}
