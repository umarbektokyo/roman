// @ts-check
// The gallery: feed, one post, profiles, log in, settings. Plain DOM, no framework.
import { hueRGB } from './gl.js';

/** @param {string} s @returns {any} */
const $ = (s) => document.querySelector(s);
const view = $('#view');
/** @type {any} */ let me = null;

/** @param {string} s */
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c] || c);
/** @param {string} iso */
function ago(iso) {
  const s = (Date.now() - Date.parse(iso)) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + ' min ago';
  if (s < 86400) return Math.floor(s / 3600) + ' h ago';
  if (s < 86400 * 30) return Math.floor(s / 86400) + ' d ago';
  return new Date(iso).toISOString().slice(0, 10);
}

/** @param {string} path @param {any} [body] @param {string} [method] */
async function api(path, body, method) {
  const r = await fetch(path, {
    method: method || (body === undefined ? 'GET' : 'POST'),
    headers: body === undefined && !method ? {} : { 'Content-Type': 'application/json', 'X-Requested-With': 'roman' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || r.statusText);
  return j;
}

let toastTimer = 0;
/** @param {string} msg @param {{label:string, fn:()=>void}} [action] */
function toast(msg, action) {
  const t = $('#toast');
  t.textContent = msg;
  if (action) {
    const b = document.createElement('button');
    b.className = 'text accent';
    b.textContent = action.label;
    b.onclick = () => { t.classList.remove('on'); action.fn(); };
    t.append(b);
  }
  t.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('on'), action ? 6000 : 2600);
}

// same encoding as the editor's recipe links (app.js)
const round = (/** @type {string} */ _k, /** @type {any} */ v) => (typeof v === 'number' ? +v.toPrecision(5) : v);
/** @param {any} p */
const encodeRecipe = (p) => btoa(unescape(encodeURIComponent(JSON.stringify(p, round)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
/** editor link that reopens a post's recipe as a remix @param {any} p */
const remixURL = (p) => '/#' + new URLSearchParams({ d: p.dataset, g: p.region, p: encodeRecipe(p.params), remix: p.id }).toString();

const heart = '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 13.6 2.6 8.4a3.2 3.2 0 0 1 4.5-4.6L8 4.7l.9-.9a3.2 3.2 0 0 1 4.5 4.6Z"/></svg>';

/** @param {any} p */
function card(p) {
  const w = p.w || 4, h = p.h || 3;
  return `<a class="card" href="/p/${p.id}" data-id="${p.id}">
    <img src="${p.thumb}" alt="${esc(p.title)}" loading="lazy" width="${w}" height="${h}">
    ${p.label ? `<span class="tag">${p.label.startsWith('simulated') ? 'simulated' : 'synthetic'}</span>` : ''}
    <span class="meta"><span class="t">${esc(p.title)}</span><span class="by">@${esc(p.author)}</span><span class="n">${p.likes ? heart + p.likes : ''}</span></span></a>`;
}

/** @param {string} url @param {HTMLElement} box @param {string} [emptyHTML] */
async function wall(url, box, emptyHTML) {
  let next = 0;
  box.innerHTML = '<div class="wall"></div><button class="text more" hidden>more</button>';
  const w = box.querySelector('.wall'), more = /** @type {HTMLButtonElement} */ (box.querySelector('.more'));
  const page = async () => {
    const j = await api(url + (url.includes('?') ? '&' : '?') + 'offset=' + next);
    if (next === 0 && !j.posts.length) { box.innerHTML = emptyHTML || '<div class="empty"><p>Nothing here yet.</p></div>'; return j; }
    w.insertAdjacentHTML('beforeend', j.posts.map(card).join(''));
    next = j.next;
    more.hidden = next < 0;
    return j;
  };
  more.onclick = page;
  return page();
}

// ---- views ------------------------------------------------------------------

async function feedView() {
  const sort = new URLSearchParams(location.search).get('sort') === 'top' ? 'top' : 'new';
  document.querySelectorAll('#tabs a').forEach((a) => a.setAttribute('aria-current', String(/** @type {HTMLElement} */ (a).dataset.sort === sort && 'page')));
  document.title = 'Roman · gallery';
  await wall('/api/feed?sort=' + sort, view, `<div class="empty"><p>No pictures yet. Be the first:</p>
    <a class="text accent go" href="/">develop one →</a></div>`);
}

/** @param {string} id */
async function postView(id) {
  let j;
  try { j = await api('/api/posts/' + encodeURIComponent(id)); } catch (e) {
    view.innerHTML = `<div class="empty"><p>${esc(/** @type {Error} */ (e).message)}.</p><a class="text accent" href="/feed">back to the gallery</a></div>`;
    return;
  }
  const p = j.post;
  document.title = `${p.title} · @${p.author}`;
  const ch = p.params?.ch || [];
  const filters = ch.map((/** @type {any} */ c, /** @type {number} */ i) =>
    `<i style="background:rgb(${hueRGB(c.h).map((v) => Math.round(v * 255)).join(',')})" title="channel ${i + 1}"></i>`).join('');
  view.innerHTML = `<article class="post">
    <div class="plate"><img src="${p.img}" alt="${esc(p.title)}" width="${p.w}" height="${p.h}"></div>
    <aside class="side">
      <h1>${esc(p.title)}</h1>
      <p class="by"><a href="/u/${esc(p.author)}">@${esc(p.author)}</a> · ${ago(p.created)}</p>
      ${p.deleted ? '<p class="warn">deleted · only you can see this</p>' : ''}
      <div class="acts">
        <button class="text like" id="like" aria-pressed="${p.liked}" title="Like (L)">${heart}<span>${p.likes}</span></button>
        <a class="text accent" href="${remixURL(p)}" title="Open this recipe in the editor (E)">remix →</a>
        <button class="text" id="copy">copy link</button>
        ${p.canDelete ? `<button class="text" id="del">${p.deleted ? 'restore' : 'delete'}</button>` : ''}
      </div>
      ${p.remixOf ? `<p class="dim">remix of <a class="text accent" href="/p/${p.remixOf.id}">${esc(p.remixOf.title)}</a> by @${esc(p.remixOf.author)}</p>` : ''}
      ${p.label ? `<p class="warn">${esc(p.label)}</p>` : ''}
      <dl class="kv">
        <dt>data</dt><dd>${esc(p.datasetTitle)}</dd>
        <dt>region</dt><dd>${esc(p.regionName)}</dd>
        <dt>colors</dt><dd><span class="dots">${filters}</span></dd>
        <dt>stretch</dt><dd>${esc(p.params?.st || '')} · β ${(+p.params?.soft || 0).toPrecision(3)} · ε ${(+p.params?.ex || 0).toFixed(2)}</dd>
        <dt>credit</dt><dd>${esc(p.credit)}</dd>
      </dl>
    </aside></article>
    <section id="remixes"></section>`;
  if (j.remixes.length) {
    const box = $('#remixes');
    box.innerHTML = `<h2 class="sec">remixes</h2><div class="wall">${j.remixes.map(card).join('')}</div>`;
  }
  $('#like').onclick = () => like(p);
  $('#copy').onclick = async () => {
    try { await navigator.clipboard.writeText(location.origin + '/p/' + p.id); toast('Link copied.'); } catch { toast('Copy the address bar to share.'); }
  };
  const del = $('#del');
  if (del) {
    let armed = false;
    del.onclick = async () => {
      if (p.deleted) { await api(`/api/posts/${p.id}/restore`, {}); route(); return; }
      if (!armed) { armed = true; del.textContent = 'click again to delete'; setTimeout(() => { armed = false; del.textContent = 'delete'; }, 3000); return; }
      await api(`/api/posts/${p.id}`, undefined, 'DELETE');
      history.pushState(null, '', '/u/' + p.author);
      route();
      toast('Deleted.', { label: 'undo', fn: async () => { await api(`/api/posts/${p.id}/restore`, {}); nav('/p/' + p.id); } });
    };
  }
}

/** @param {any} p */
async function like(p) {
  if (!me) { nav('/login?next=' + encodeURIComponent(location.pathname)); return; }
  try {
    const j = await api(`/api/posts/${p.id}/like`, { on: !p.liked });
    Object.assign(p, j.post);
    const b = $('#like');
    b.setAttribute('aria-pressed', String(p.liked));
    b.querySelector('span').textContent = p.likes;
  } catch (e) { toast(/** @type {Error} */ (e).message); }
}

/** @param {string} handle */
async function userView(handle) {
  document.title = '@' + handle + ' · Roman';
  view.innerHTML = '<div class="who"></div><div id="ug"></div>';
  try {
    const j = await wall('/api/feed?user=' + encodeURIComponent(handle), $('#ug'),
      `<div class="empty"><p>No pictures yet.</p>${me?.handle === handle ? '<a class="text accent go" href="/">develop one →</a>' : ''}</div>`);
    const u = j.user || { handle, posts: 0, created: '' };
    view.querySelector('.who').innerHTML = `<h1>@${esc(u.handle)}</h1><span class="dim">${u.posts} picture${u.posts === 1 ? '' : 's'}${u.created ? ' · joined ' + u.created.slice(0, 10) : ''}</span>
      ${me?.handle === u.handle ? '<a class="text" href="/settings">settings</a>' : ''}`;
  } catch (e) { view.innerHTML = `<div class="empty"><p>${esc(/** @type {Error} */ (e).message)}.</p></div>`; }
}

function loginView() {
  const next = new URLSearchParams(location.search).get('next') || '/feed';
  const safeNext = next.startsWith('/') && !next.startsWith('//') ? next : '/feed';
  let create = new URLSearchParams(location.search).has('new');
  const draw = () => {
    document.title = (create ? 'Create account' : 'Log in') + ' · Roman';
    view.innerHTML = `<form class="form" id="f" autocomplete="on">
      <h1>${create ? 'create an account' : 'log in'}</h1>
      <label for="h">handle</label><input id="h" name="username" autocomplete="username" autocapitalize="none" spellcheck="false" required minlength="3" maxlength="20" pattern="[a-zA-Z0-9_]+">
      <label for="pw">password${create ? ' · at least 10 characters' : ''}</label>
      <input id="pw" name="password" type="password" autocomplete="${create ? 'new-password' : 'current-password'}" required minlength="${create ? 10 : 1}">
      <p class="err" id="err"></p>
      <div class="row"><button class="text accent go" type="submit">${create ? 'create →' : 'log in →'}</button>
        <button class="text" type="button" id="sw">${create ? 'I have an account' : 'create an account'}</button></div>
      ${create ? '<p class="note">No email needed, so there is no reset link: keep the password somewhere safe. Your handle is public.</p>' : ''}
    </form>`;
    $('#sw').onclick = () => { create = !create; draw(); };
    $('#f').onsubmit = async (/** @type {Event} */ e) => {
      e.preventDefault();
      $('#err').textContent = '';
      try {
        const j = await api(create ? '/api/signup' : '/api/login', { handle: $('#h').value, password: $('#pw').value });
        me = j.user;
        location.href = safeNext;
      } catch (err) { $('#err').textContent = /** @type {Error} */ (err).message; }
    };
    $('#h').focus();
  };
  draw();
}

function settingsView() {
  if (!me) { nav('/login?next=/settings'); return; }
  document.title = 'Settings · Roman';
  view.innerHTML = `<div class="form">
    <h1>settings</h1>
    <p class="dim">Logged in as <a class="text accent" href="/u/${esc(me.handle)}">@${esc(me.handle)}</a>${me.admin ? ' · admin' : ''}</p>
    <form id="pwf"><label for="cur">current password</label><input id="cur" type="password" autocomplete="current-password" required>
      <label for="new">new password · at least 10 characters</label><input id="new" type="password" autocomplete="new-password" required minlength="10">
      <p class="err" id="perr"></p><div class="row"><button class="text accent" type="submit">change password</button></div></form>
    ${me.admin ? `<form id="rf"><label for="rh">reset someone's password (admin)</label><input id="rh" placeholder="handle" autocapitalize="none">
      <p class="err" id="rerr"></p><div class="row"><button class="text" type="submit">reset</button></div></form>` : ''}
    <div class="row" style="margin-top:48px"><button class="text" id="out">log out</button></div>
  </div>`;
  $('#pwf').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    try { const j = await api('/api/password', { current: $('#cur').value, new: $('#new').value }); $('#perr').textContent = ''; toast(j.ok); $('#pwf').reset(); } catch (err) { $('#perr').textContent = /** @type {Error} */ (err).message; }
  };
  const rf = $('#rf');
  if (rf) rf.onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    try { const j = await api('/api/admin/reset', { handle: $('#rh').value }); $('#rerr').textContent = `new password (shown once): ${j.password}`; } catch (err) { $('#rerr').textContent = /** @type {Error} */ (err).message; }
  };
  $('#out').onclick = async () => { await api('/api/logout', {}); me = null; location.href = '/feed'; };
}

// ---- routing ----------------------------------------------------------------

/** @param {string} url */
function nav(url) { history.pushState(null, '', url); route(); scrollTo(0, 0); }

async function route() {
  const path = location.pathname;
  let m;
  if ((m = path.match(/^\/p\/([a-z2-9]{12})$/))) await postView(m[1]);
  else if ((m = path.match(/^\/u\/([a-z0-9_]{1,20})$/i))) await userView(m[1].toLowerCase());
  else if (path === '/login') loginView();
  else if (path === '/settings') settingsView();
  else await feedView();
}

document.addEventListener('click', (e) => {
  const a = /** @type {HTMLElement} */ (e.target).closest('a');
  if (!a || a.target || e.metaKey || e.ctrlKey || e.shiftKey) return;
  const u = new URL(a.href, location.href);
  if (u.origin === location.origin && /^\/(feed|p\/|u\/|login|settings)/.test(u.pathname)) { e.preventDefault(); nav(u.pathname + u.search); }
});
addEventListener('popstate', route);

addEventListener('keydown', (e) => {
  const tgt = /** @type {HTMLElement} */ (e.target);
  if (tgt.matches('input, textarea') || e.metaKey || e.ctrlKey || e.altKey) return;
  const id = location.pathname.match(/^\/p\/(.+)$/)?.[1];
  const k = e.key.toLowerCase();
  if (k === '?') $('#keys').hidden = !$('#keys').hidden;
  else if (k === 'escape') { if (!$('#keys').hidden) $('#keys').hidden = true; else if (id) nav('/feed'); }
  else if (k === 'd') location.href = '/';
  else if (id && k === 'l') $('#like')?.click();
  else if (id && k === 'e') document.querySelector('.acts a.accent')?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  else if (k === 'j' || k === 'k') {
    const cards = [...document.querySelectorAll('.wall .card')];
    if (!cards.length) return;
    const i = cards.indexOf(/** @type {Element} */ (document.activeElement));
    const n = Math.min(Math.max(i + (k === 'j' ? 1 : -1), 0), cards.length - 1);
    /** @type {HTMLElement} */ (cards[n]).focus();
    cards[n].scrollIntoView({ block: 'nearest' });
  } else return;
  e.preventDefault();
});
$('#btnKeys').onclick = () => { $('#keys').hidden = !$('#keys').hidden; };
document.querySelectorAll('[data-close]').forEach((b) => (/** @type {HTMLElement} */ (b).onclick = () => { $('#keys').hidden = true; }));

// refresh the wall every minute while visible, and on focus
let lastLoad = Date.now();
const refresh = () => { if (document.visibilityState === 'visible' && Date.now() - lastLoad > 55000 && /^\/(feed|u\/)/.test(location.pathname)) { lastLoad = Date.now(); route(); } };
setInterval(refresh, 60000);
addEventListener('focus', refresh);

(async () => {
  try { me = (await api('/api/me')).user; } catch { me = null; }
  const who = $('#who');
  if (me) { who.textContent = '@' + me.handle; who.href = '/u/' + me.handle; who.classList.remove('accent'); }
  else who.href = '/login?next=' + encodeURIComponent(location.pathname + location.search);
  await route();
})();
