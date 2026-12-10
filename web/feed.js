// @ts-check
// The site around the editor: home (a lander when logged out, the feed when
// logged in), the gallery, one picture, profiles, join/log in, settings.
import { avatar } from './avatar.js';
import { hueRGB } from './gl.js';
import { applyBrand } from './brand.js';
import { pfp } from './pfp.js';
import * as Acct from './account.js';

/** @param {string} s @returns {any} */
const $ = (s) => document.querySelector(s);
/** @param {any} s */
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c] || c);
const view = $('#view');

/** @param {string} iso */
function ago(iso) {
  const s = (Date.now() - Date.parse(iso)) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + ' min ago';
  if (s < 86400) return Math.floor(s / 3600) + ' h ago';
  if (s < 86400 * 30) return Math.floor(s / 86400) + ' d ago';
  return new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

/** @param {string} path @param {any} [body] @param {string} [method] */
async function api(path, body, method) {
  const opt = /** @type {RequestInit} */ ({ method: method || (body === undefined ? 'GET' : 'POST'), headers: {} });
  if (opt.method !== 'GET') opt.headers = { 'Content-Type': 'application/json', 'X-Requested-With': 'roman' };
  if (body !== undefined) opt.body = JSON.stringify(body);
  const r = await fetch(path, opt);
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw Object.assign(new Error(j.error || `HTTP ${r.status}`), { status: r.status });
  return j;
}

let toastTimer = 0;
/** @param {string} msg @param {{label:string, run:()=>void}} [action] */
function toast(msg, action) {
  const t = $('#toast');
  t.textContent = msg;
  if (action) {
    const b = document.createElement('button');
    b.className = 'link';
    b.textContent = action.label;
    b.onclick = () => { t.classList.remove('on'); action.run(); };
    t.append(b);
  }
  t.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('on'), action ? 8000 : 3200);
}

// recipes travel to the editor in the URL fragment
/** @param {string} _k @param {any} v */
const round = (_k, v) => (typeof v === 'number' ? +v.toPrecision(5) : v);
/** @param {any} p */
const encodeRecipe = (p) => btoa(unescape(encodeURIComponent(JSON.stringify(p, round)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
/** @param {any} p */
const remixURL = (p) => '/develop#' + new URLSearchParams({ d: p.dataset, g: p.region, p: encodeRecipe(p.params), remix: p.id }).toString();

const heart = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20.5s-7.5-4.6-7.5-10.2A4.3 4.3 0 0 1 12 7.6a4.3 4.3 0 0 1 7.5 2.7c0 5.6-7.5 10.2-7.5 10.2z"/></svg>';

/** @type {any} */ let me = undefined;
/** Helpers for the account pages. @type {import('./account.js').Ctx} */
const ctx = { view, api, toast, esc, nav: (u) => nav(u), getMe: () => me, setMe: (u) => { me = u; renderWho(); } };

async function whoami() {
  if (me === undefined) me = (await api('/api/me').catch(() => ({ user: null }))).user;
  return me;
}
function renderWho() {
  const w = $('#who');
  if (me) w.innerHTML = `<a class="bell" href="/activity" title="Activity" aria-label="Activity${me.unread ? `, ${me.unread} new` : ''}"><svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M6 16V11a6 6 0 0 1 12 0v5l1.5 2h-15zM10 20a2 2 0 0 0 4 0" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"/></svg>${me.unread ? '<i class="dot"></i>' : ''}</a><a class="pill" href="/develop">Develop</a><a class="me" href="/u/${esc(me.handle)}" title="Your profile">${avatar(me.handle, 30)}</a>`;
  else w.innerHTML = `<a class="link" href="/login">Log in</a><a class="pill" href="/join">Join</a>`;
}

/** @param {number} h hue in degrees, < 0 = white */
const hueCSS = (h) => `rgb(${hueRGB(h).map((v) => Math.round(70 + v * 185)).join(',')})`;

// ---------- pieces ----------------------------------------------------------------

/** @param {any} p */
function card(p) {
  const ratio = p.h && p.w ? (p.h / p.w) * 100 : 100;
  const where = p.label ? 'Simulated' : p.datasetTitle || '';
  return `<a class="card" href="/p/${p.id}" data-id="${p.id}" data-r="${Math.min(Math.max(ratio, 40), 180).toFixed(1)}">
    <span class="ph" style="padding-top:${Math.min(Math.max(ratio, 40), 180).toFixed(1)}%"><img src="${p.thumb}" alt="${esc(p.title)}" loading="lazy" decoding="async"></span>
    <span class="meta"><span class="t">${esc(p.title || 'Untitled')}</span>
      ${where ? `<span class="tg">${esc(where)}</span>` : ''}
      <span class="by">${avatar(p.author, 18)}${esc(p.author)}</span>
      <span class="n">${heart}${p.likes}</span></span>
  </a>`;
}

/**
 * A masonry wall that keeps reading order across rows (the next picture goes
 * to the shortest column) and loads more as you reach the end.
 * @param {string} url @param {HTMLElement} box @param {string} emptyHTML
 */
async function wall(url, box, emptyHTML) {
  let offset = 0, busy = false;
  const grid = document.createElement('div');
  grid.className = 'wall';
  const more = document.createElement('button');
  more.className = 'link more';
  more.textContent = 'Show more';
  more.hidden = true;
  box.append(grid, more);
  /** @type {string[]} */ const cards = [];
  /** @type {number[]} */ const ratios = [];
  let cols = 0;
  const layout = (/** @type {boolean} */ all) => {
    const w = grid.clientWidth || innerWidth;
    const n = w < 560 ? 2 : Math.max(2, Math.min(4, Math.floor((w + 12) / 292)));
    if (all || n !== cols) { cols = n; grid.style.setProperty('--n', String(n)); grid.innerHTML = Array.from({ length: n }, () => '<div class="col"></div>').join(''); }
    const colEls = /** @type {HTMLElement[]} */ ([...grid.children]);
    const h = colEls.map((c) => [...c.children].reduce((a, el) => a + +(/** @type {any} */ (el).dataset.r) + 14, 0));
    const placed = colEls.reduce((a, c) => a + c.children.length, 0);
    for (let i = placed; i < cards.length; i++) {
      const k = h.indexOf(Math.min(...h));
      colEls[k].insertAdjacentHTML('beforeend', cards[i]);
      h[k] += ratios[i] + 14;
    }
  };
  const page = async () => {
    if (busy || offset < 0) return null;
    busy = true;
    try {
      const sep = url.includes('?') ? '&' : '?';
      const j = await api(`${url}${sep}offset=${offset}&limit=24`);
      const posts = j.posts || [];
      if (!offset && !posts.length) { box.innerHTML = emptyHTML; offset = -1; return j; }
      for (const p of posts) { cards.push(card(p)); ratios.push(p.h && p.w ? Math.min(Math.max((p.h / p.w) * 100, 40), 180) : 100); }
      layout(false);
      offset = j.next;
      more.hidden = j.next < 0;
      return j;
    } finally { busy = false; }
  };
  more.onclick = page;
  const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) page(); }, { rootMargin: '600px' });
  io.observe(more);
  let t = 0;
  const onResize = () => { clearTimeout(t); t = setTimeout(() => { if (!grid.isConnected) { removeEventListener('resize', onResize); io.disconnect(); return; } layout(true); }, 120); };
  addEventListener('resize', onResize);
  return page();
}

/** Chips that filter the gallery by what was photographed. @param {any[]} targets @param {string} cur */
function targetChips(targets, cur) {
  if (!targets || targets.length < 2) return '';
  const q = new URLSearchParams(location.search);
  const href = (/** @type {string} */ id) => { const u = new URLSearchParams(q); if (id) u.set('target', id); else u.delete('target'); const s = u.toString(); return location.pathname + (s ? '?' + s.replace(/=(&|$)/g, '$1') : ''); };
  const all = targets.reduce((a, t) => a + t.n, 0);
  return `<nav class="chips" aria-label="What was photographed">
    <a href="${href('')}" ${!cur ? 'aria-current="true"' : ''}>All <span class="num">${all}</span></a>
    ${targets.map((t) => `<a href="${href(t.id)}" ${cur === t.id ? 'aria-current="true"' : ''}>${esc(t.title)} <span class="num">${t.n}</span></a>`).join('')}</nav>`;
}

/** @param {'new'|'top'|'following'} cur */
function tabs(cur) {
  const t = me ? [['new', '/', 'For you'], ['following', '/following', 'Following'], ['top', '/top', 'Top']] : [['new', '/top?new', 'New'], ['top', '/top', 'Top']];
  return `<nav class="tabs" aria-label="Sort">${t.map(([k, href, label]) => `<a href="${href}" ${cur === k ? 'aria-current="page"' : ''}>${label}</a>`).join('')}</nav>`;
}

// ---------- views ----------------------------------------------------------------

async function lander() {
  document.title = "Roman · develop the telescope's first pictures";
  view.className = 'lander';
  view.innerHTML = `
  <section class="hero">
    <div class="hero-img" id="heroImg"></div>
    <div class="hero-text">
      <p class="kicker">NASA's Nancy Grace Roman Space Telescope</p>
      <h1>Develop Roman's<br>first pictures.</h1>
      <p class="lede">Real data from NASA's newest space telescope, straight from the archive. Pick a patch of sky, turn its infrared light into color, and share what you make.</p>
      <p class="cta"><a class="pill big" href="/develop">Start developing</a><a class="link" href="#made">See what people made</a></p>
      <p class="hero-credit" id="heroCredit"></p>
    </div>
  </section>
  <section class="steps" aria-label="How it works">
    <div><h3><span class="step">01</span>Pick a patch of sky</h3><p>Roman has already looked at the Orion Nebula, the Large Magellanic Cloud, the heart of the Milky Way and more. Choose a place on the sky map.</p></div>
    <div><h3><span class="step">02</span>Develop it</h3><p>The telescope sees in infrared, so there is no "true" color. You decide which light becomes which color, how bright, how soft.</p></div>
    <div><h3><span class="step">03</span>Share it</h3><p>Post it to the gallery, download it full size, or remix someone else's picture.</p></div>
  </section>
  <section class="made" id="made"><h2 class="sec">Made by people</h2><div id="landerWall"></div>
    <p class="center"><a class="link" href="/top">Open the gallery →</a></p></section>`;
  // the hero is always a real Roman frame; the wall below shows what people made
  const img = new Image();
  img.alt = 'The Trapezium in the Orion Nebula, seen by the Roman Space Telescope';
  img.onload = () => { $('#heroImg')?.append(img); requestAnimationFrame(() => img.classList.add('in')); };
  img.src = '/hero-orion.jpg';
  $('#heroCredit').innerHTML = 'The Trapezium, Orion Nebula. Roman WFI, five infrared filters, developed here with the default recipe. NASA, STScI. <a href="/develop#d=roman-orion&g=083m06x57y60">Develop it yourself →</a>';
  await wall('/api/feed?sort=top', $('#landerWall'),
    '<p class="empty">Nothing here yet. <a class="link" href="/develop">Be the first →</a></p>').catch(() => null);
}

/** @param {'new'|'top'|'following'} sort */
async function feed(sort) {
  document.title = sort === 'top' ? 'Gallery · Roman' : 'Roman';
  view.className = 'page';
  const head = sort === 'top' ? 'Gallery' : sort === 'following' ? 'Following' : me ? `Hi, ${esc(me.name || '@' + me.handle)}` : 'New pictures';
  view.innerHTML = `<div class="head"><h1>${head}</h1>${tabs(sort)}</div><div id="chips"></div><div id="w"></div>`;
  const empty = sort === 'following'
    ? '<div class="empty"><p>Pictures from people you follow show up here.</p><a class="link" href="/top">Find people in the gallery →</a></div>'
    : '<div class="empty"><p>No pictures yet.</p><a class="pill" href="/develop">Develop the first one</a></div>';
  const target = new URLSearchParams(location.search).get('target') || '';
  const q = new URLSearchParams();
  if (sort !== 'new') q.set('sort', sort);
  if (target) q.set('target', target);
  const j = await wall('/api/feed' + (q.toString() ? '?' + q : ''), $('#w'), empty);
  $('#chips').innerHTML = targetChips(j?.targets, target);
}

/** @param {string} id */
async function postView(id) {
  view.className = 'page';
  let j;
  try { j = await api('/api/posts/' + id); } catch (e) {
    view.innerHTML = `<div class="empty"><p>${/** @type {any} */ (e).status === 404 ? 'This picture was deleted, or never existed.' : 'Could not load this picture.'}</p><a class="link" href="/top">Go to the gallery</a></div>`;
    return;
  }
  const p = j.post;
  document.title = `${p.title || 'Untitled'} · @${p.author} · Roman`;
  let ch = [];
  try { ch = (typeof p.params === 'string' ? JSON.parse(p.params) : p.params).ch || []; } catch { /* no recipe */ }
  const dots = ch.map((/** @type {any} */ c) => `<span><i class="dot" style="background:${c.on === false ? '#333' : hueCSS(c.h)}"></i>${esc(c.f)}</span>`).join('');
  view.innerHTML = `<article class="post">
    <figure class="plate"><img src="${p.img}" alt="${esc(p.title)}" width="${p.w}" height="${p.h}"></figure>
    <aside class="side">
      <h1>${esc(p.title || 'Untitled')}</h1>
      <div class="byline"><a class="author" href="/u/${esc(p.author)}">${avatar(p.author, 34)}<span><b>@${esc(p.author)}</b><span class="dim">${ago(p.created)}</span></span></a>${me && !p.mine ? '<button class="pill ghost small" id="fol" data-quiet hidden>Follow</button>' : ''}</div>
      ${p.label ? `<p class="label">${esc(p.label)}</p>` : ''}
      ${p.gone === 'moderator' ? `<p class="notice">A moderator removed this picture: ${esc(p.why)}. Only you can see it. Disagree? Write to the contact on the <a class="link" href="/privacy">privacy page</a>.</p>` : p.deleted ? '<p class="notice">Deleted. Only you can see it.</p>' : ''}
      <div class="acts">
        <button class="like" id="like" aria-pressed="${p.liked}" title="Like (L)">${heart}<span id="likes">${p.likes}</span></button>
        <a class="pill" id="remix" href="${remixURL(p)}" title="Open this recipe in the editor (R)">Remix</a>
        <button class="link" id="share">Share</button>
        <a class="link" href="${p.img}" download="roman-${p.id}.jpg">Download</a>
        ${p.canDelete ? '<button class="link danger" id="del">Delete</button>' : ''}
      </div>
      ${p.remixOf ? `<p class="dim">Remix of <a class="link" href="/p/${p.remixOf.id}">${esc(p.remixOf.title || 'a picture')}</a> by @${esc(p.remixOf.author)}</p>` : ''}
      <dl class="kv">
        <dt>Target</dt><dd>${esc(p.datasetTitle)}</dd>
        <dt>Where</dt><dd>${esc(p.regionName)}</dd>
        <dt>Filters</dt><dd class="dots">${dots || '—'}</dd>
        <dt>Credit</dt><dd>${esc(p.credit)}</dd>
      </dl>
      <section class="comments" aria-label="Comments"><h2 class="sec small">Comments <span class="faint" id="ncom">${p.comments || ''}</span></h2>
        <ol id="clist"></ol>
        ${me ? `<form id="cform" class="cform">${avatar(me.handle, 28)}<textarea id="ctext" rows="1" maxlength="500" placeholder="Say something about it" aria-label="Comment"></textarea><button class="pill ghost small" type="submit">Send</button></form>`
    : `<p class="dim"><a class="link" href="/join?next=/p/${p.id}">Join</a> or <a class="link" href="/login?next=/p/${p.id}">log in</a> to comment.</p>`}
      </section>
      ${!p.mine ? '<p class="fine"><button class="link faint small" id="rep">Report this picture</button></p>' : ''}
    </aside></article>
    <section id="remixes"></section>`;
  $('#like').onclick = () => like(p);
  $('#share').onclick = async () => {
    const url = location.origin + '/p/' + p.id;
    if (navigator.share && matchMedia('(pointer: coarse)').matches) { navigator.share({ url, title: p.title }).catch(() => {}); return; }
    try { await navigator.clipboard.writeText(url); toast('Link copied'); } catch { toast(url); }
  };
  const del = $('#del');
  if (del) {
    del.onclick = async () => {
      if (!del.dataset.armed) {
        del.dataset.armed = '1';
        del.textContent = 'Click again to delete';
        setTimeout(() => { del.dataset.armed = ''; del.textContent = 'Delete'; }, 3000);
        return;
      }
      await api('/api/posts/' + p.id, undefined, 'DELETE');
      nav('/u/' + p.author);
      toast('Picture deleted', { label: 'Undo', run: async () => { await api(`/api/posts/${p.id}/restore`, {}); nav('/p/' + p.id); } });
    };
  }
  comments(p);
  if ($('#rep')) $('#rep').onclick = () => Acct.report(ctx, 'post', p.id);
  if ($('#fol')) followButton($('#fol'), p.author);
  if (j.remixes?.length) $('#remixes').innerHTML = '<h2 class="sec">Remixes</h2><div class="wall">' + j.remixes.map(card).join('') + '</div>';
}


/** @param {any} p */
async function comments(p) {
  const list = $('#clist');
  const draw = (/** @type {any[]} */ cs) => {
    list.innerHTML = cs.map((c) => `<li data-id="${c.id}">${avatar(c.author, 28)}<div><p class="cmeta"><a href="/u/${esc(c.author)}"><b>${esc(c.name || '@' + c.author)}</b></a> <span class="faint">${ago(c.created)}</span>
      ${c.canDelete ? '<button class="link danger small" data-del>Delete</button>' : me && c.author !== me.handle ? '<button class="link faint small" data-rep>Report</button>' : ''}</p><p class="ctext">${esc(c.text)}</p></div></li>`).join('');
    $('#ncom').textContent = cs.length || '';
    list.querySelectorAll('[data-rep]').forEach((/** @type {HTMLElement} */ b) => { b.onclick = () => Acct.report(ctx, 'comment', /** @type {HTMLElement} */ (b.closest('li')).dataset.id || ''); });
    list.querySelectorAll('[data-del]').forEach((/** @type {HTMLButtonElement} */ b) => {
      b.onclick = async () => {
        if (!b.dataset.armed) { b.dataset.armed = '1'; b.textContent = 'Click again'; setTimeout(() => { b.dataset.armed = ''; b.textContent = 'Delete'; }, 3000); return; }
        const id = /** @type {HTMLElement} */ (b.closest('li')).dataset.id;
        await api('/api/comments/' + id, undefined, 'DELETE');
        load();
        toast('Comment deleted', { label: 'Undo', run: async () => { await api(`/api/comments/${id}?undo=1`, undefined, 'DELETE'); load(); } });
      };
    });
  };
  const load = async () => draw((await api(`/api/posts/${p.id}/comments`).catch(() => ({ comments: [] }))).comments || []);
  await load();
  const f = $('#cform');
  if (!f) return;
  const ta = $('#ctext');
  ta.oninput = () => { ta.style.height = 'auto'; ta.style.height = Math.min(ta.scrollHeight, 160) + 'px'; };
  ta.onkeydown = (/** @type {KeyboardEvent} */ e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) f.requestSubmit(); };
  f.onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    const text = ta.value.trim();
    if (!text) return;
    const btn = f.querySelector('button');
    btn.disabled = true;
    try { await api(`/api/posts/${p.id}/comments`, { text }); ta.value = ''; ta.style.height = ''; await load(); }
    catch (err) { toast(/** @type {Error} */ (err).message); }
    btn.disabled = false;
  };
}

/** A Follow / Following toggle. @param {HTMLButtonElement} b @param {string} handle @param {boolean} [known] @param {(n:number)=>void} [onCount] */
async function followButton(b, handle, known, onCount) {
  let on = known ?? !!(await api('/api/feed?limit=1&user=' + encodeURIComponent(handle)).catch(() => ({}))).user?.followed;
  const draw = () => { b.textContent = on ? 'Following' : 'Follow'; b.classList.toggle('ghost', on || 'quiet' in b.dataset); b.setAttribute('aria-pressed', String(on)); b.hidden = false; };
  draw();
  b.onclick = async () => {
    if (!me) { nav('/join?next=' + encodeURIComponent(location.pathname)); return; }
    try { const j = await api('/api/follow/' + encodeURIComponent(handle), { on: !on }); on = j.following; draw(); onCount?.(j.followers); }
    catch (e) { toast(/** @type {Error} */ (e).message); }
  };
}

async function activity() {
  view.className = 'page narrow wide';
  if (!(await whoami())) { nav('/login?next=/activity'); return; }
  document.title = 'Activity · Roman';
  view.innerHTML = '<div class="head"><h1>Activity</h1></div><ol class="activity" id="act"></ol>';
  const j = await api('/api/activity').catch(() => ({ events: [] }));
  const ev = j.events || [];
  const say = (/** @type {any} */ e) => e.kind === 'like' ? 'liked' : e.kind === 'comment' ? 'commented on' : e.kind === 'remix' ? 'remixed' : 'started following you';
  $('#act').innerHTML = ev.length ? ev.map((/** @type {any} */ e) => `<li class="${e.unread ? 'new' : ''}">
      <a href="/u/${esc(e.actor)}">${avatar(e.actor, 36)}</a>
      <div><p><a href="/u/${esc(e.actor)}"><b>@${esc(e.actor)}</b></a> ${say(e)} ${e.post ? `<a href="/p/${e.post.id}">${esc(e.post.title || 'your picture')}</a>` : ''}</p>
        ${e.comment ? `<p class="ctext">“${esc(e.comment)}”</p>` : ''}<p class="faint">${ago(e.at)}</p></div>
      ${e.thumb ? `<a class="athumb" href="/p/${e.post.id}"><img src="${e.thumb}" alt="" loading="lazy"></a>` : ''}</li>`).join('')
    : '<li class="empty"><p>Nothing yet. When people like, comment on or remix your pictures, or follow you, it shows up here.</p></li>';
  if (j.unread) { await api('/api/activity/seen', {}).catch(() => {}); me.unread = 0; renderWho(); }
}

/** @param {any} p */
async function like(p) {
  if (!(await whoami())) { nav('/join?next=' + encodeURIComponent(location.pathname)); return; }
  const on = $('#like').getAttribute('aria-pressed') !== 'true';
  try {
    const j = await api(`/api/posts/${p.id}/like`, { on });
    $('#like').setAttribute('aria-pressed', String(j.post.liked));
    $('#likes').textContent = j.post.likes;
  } catch (e) { toast(/** @type {Error} */ (e).message); }
}

/** @param {string} handle */
async function profile(handle) {
  view.className = 'page';
  view.innerHTML = '<div id="prof"></div><div id="w"></div>';
  let j;
  try {
    j = await wall('/api/feed?user=' + encodeURIComponent(handle), $('#w'), me?.handle === handle
      ? '<div class="empty"><p>Your pictures will show up here.</p><a class="pill" href="/develop#explore">Develop your first one</a></div>'
      : '<p class="empty">No pictures yet.</p>');
  } catch {
    view.innerHTML = '<div class="empty"><p>No one here goes by that name.</p><a class="link" href="/top">Go to the gallery</a></div>';
    return;
  }
  const u = j.user;
  const mine = me && me.handle === u.handle;
  document.title = `${u.name || '@' + u.handle} · Roman`;
  const draw = () => {
    $('#prof').innerHTML = `<header class="profile">
      ${avatar(u.handle, 88)}
      <div class="pinfo">
        <h1>${esc(u.name || '@' + u.handle)}</h1>
        <p class="dim">${u.name ? '@' + esc(u.handle) + ' · ' : ''}Joined ${new Date(u.created).toLocaleDateString(undefined, { month: 'long', year: 'numeric' })}</p>
        ${u.bio ? `<p class="bio">${esc(u.bio)}</p>` : mine ? '<p class="bio faint">No bio yet.</p>' : ''}
        <p class="stats"><b>${u.posts}</b> picture${u.posts === 1 ? '' : 's'} <span class="faint">·</span> <b id="nfol">${u.followers}</b> follower${u.followers === 1 ? '' : 's'} <span class="faint">·</span> <b>${u.following}</b> following <span class="faint">·</span> <b>${u.likes}</b> like${u.likes === 1 ? '' : 's'}</p>
        ${mine ? '<p class="pacts"><button class="pill ghost" id="edit">Edit profile</button><a class="link" href="/pfp">Profile picture</a><a class="link" href="/settings">Settings</a></p>' : '<p class="pacts"><button class="pill" id="fol" hidden>Follow</button></p>'}
      </div></header>`;
    if (mine) $('#edit').onclick = editProfile;
    else followButton($('#fol'), u.handle, !!u.followed, (n) => { u.followers = n; $('#nfol').textContent = n; });
  };
  const editProfile = () => {
    $('#prof').innerHTML = `<form class="profile edit" id="pf">
      ${avatar(u.handle, 88)}
      <div class="pinfo">
        <label for="pn">Name</label><input id="pn" maxlength="40" value="${esc(u.name)}" placeholder="How people see you (optional)" autocomplete="name">
        <label for="pb">Bio <span class="faint" id="pbn"></span></label><textarea id="pb" maxlength="200" rows="3" placeholder="A line or two about you">${esc(u.bio)}</textarea>
        <p class="pacts"><button class="pill" type="submit">Save</button><button class="link" type="button" id="cancel">Cancel</button></p>
      </div></form>`;
    const count = () => { $('#pbn').textContent = `${$('#pb').value.length} / 200`; };
    $('#pb').oninput = count;
    count();
    $('#pn').focus();
    $('#cancel').onclick = draw;
    $('#pf').onsubmit = async (/** @type {Event} */ e) => {
      e.preventDefault();
      try {
        const r = await api('/api/profile', { name: $('#pn').value, bio: $('#pb').value });
        Object.assign(u, r.user);
        draw();
        toast('Profile saved');
      } catch (err) { toast(/** @type {Error} */ (err).message); }
    };
  };
  draw();
  if (mine && new URLSearchParams(location.search).has('edit')) editProfile();
}


// ---------- routing --------------------------------------------------------------

/** @param {string} url */
function nav(url) { history.pushState(null, '', url); route(); scrollTo(0, 0); }

let lastLoad = 0;
async function route() {
  lastLoad = Date.now();
  const path = location.pathname;
  if (path === '/' && /[#&]d=/.test(location.hash)) { location.replace('/develop' + location.hash); return; } // old editor links
  await whoami();
  renderWho();
  document.querySelectorAll('[data-nav]').forEach((a) => {
    if (path === '/top' && a.getAttribute('data-nav') === 'top') a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
  let m;
  if (path === '/') await (me ? feed('new') : lander());
  else if (path === '/top') await feed(location.search.includes('new') ? 'new' : 'top');
  else if (path === '/following') await (me ? feed('following') : (nav('/login?next=/following'), null));
  else if (path === '/activity') await activity();
  else if ((m = path.match(/^\/p\/([a-z2-9]+)$/))) await postView(m[1]);
  else if ((m = path.match(/^\/u\/([a-z0-9_]+)$/))) await profile(m[1]);
  else if (path === '/login') Acct.auth(ctx, 'login');
  else if (path === '/join') Acct.auth(ctx, 'join');
  else if (path === '/recover') Acct.recover(ctx);
  else if (path === '/settings') await (me ? Acct.settings(ctx) : (nav('/login?next=/settings'), null));
  else if (path === '/admin') await Acct.admin(ctx);
  else if (path === '/about') Acct.about(ctx);
  else if (path === '/privacy') await Acct.privacy(ctx);
  else if (path === '/terms') Acct.terms(ctx);
  else if (path === '/explore') location.replace('/develop#explore');
  else if (path === '/pfp') await pfp(view, toast);
  else { document.title = 'Not found · Roman'; view.className = 'page narrow'; view.innerHTML = '<div class="empty"><h1>Nothing at this address</h1><p class="dim">The link may be old, or the picture was deleted.</p><p><a class="pill" href="/">Home</a> <a class="link" href="/top">Gallery</a></p></div>'; }
}

// same-origin links route in the page; the editor and files load normally
document.addEventListener('click', (e) => {
  const a = /** @type {HTMLElement} */ (e.target).closest('a');
  if (!a || a.target || a.hasAttribute('download') || e.metaKey || e.ctrlKey || e.shiftKey || e.button) return;
  const u = new URL(a.href, location.href);
  if (u.origin !== location.origin || u.pathname.startsWith('/develop') || u.pathname.startsWith('/img/')) return;
  if (u.pathname === location.pathname && u.hash) return; // in-page anchor
  e.preventDefault();
  nav(u.pathname + u.search);
});
addEventListener('popstate', route);

addEventListener('keydown', (e) => {
  const t = /** @type {HTMLElement} */ (e.target);
  if (t.matches('input, textarea, select') || e.metaKey || e.ctrlKey || e.altKey) return;
  if (e.key === 'Escape') {
    if (!$('#keys').hidden) $('#keys').hidden = true;
    else if (location.pathname.startsWith('/p/')) { if (history.length > 1) history.back(); else nav('/'); }
    return;
  }
  if (e.key === '?') { $('#keys').hidden = !$('#keys').hidden; return; }
  const k = e.key.toLowerCase();
  if (k === 'd') location.href = '/develop';
  else if (k === 'g') nav('/top');
  else if (k === 'l' && $('#like')) $('#like').click();
  else if (k === 'r' && $('#remix')) location.href = $('#remix').href;
  else if (k === 'j' || k === 'k') {
    const cards = [...document.querySelectorAll('.card')];
    if (!cards.length) return;
    const i = cards.indexOf(/** @type {Element} */ (document.activeElement));
    const n = /** @type {HTMLElement} */ (cards[Math.max(0, Math.min(cards.length - 1, i + (k === 'j' ? 1 : -1)))]);
    n.focus();
    n.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
  }
});
$('#btnKeys').onclick = () => { $('#keys').hidden = false; };
$('[data-close]').onclick = () => { $('#keys').hidden = true; };

// fresh while visible: every minute, and when the tab comes back
const refresh = () => {
  if (document.visibilityState !== 'visible' || Date.now() - lastLoad < 55000) return;
  const p = location.pathname;
  if ((p === '/' && me) || p === '/top' || p === '/following' || p === '/activity' || p.startsWith('/u/')) { me = undefined; route(); }
};
setInterval(refresh, 60000);
addEventListener('focus', refresh);

applyBrand();
route();
