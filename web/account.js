// @ts-check
// Account pages: join (with consent and recovery codes), log in, recover,
// settings (password, codes, your data, devices, delete), the legal pages,
// About, reporting and the moderator queue. feed.js routes here and passes
// its helpers in `ctx`.
import { SCOPES, scope, setScope } from './brand.js';

/**
 * @typedef {object} Ctx
 * @property {HTMLElement} view
 * @property {(path: string, body?: any, method?: string) => Promise<any>} api
 * @property {(msg: string, action?: {label: string, run: () => void}) => void} toast
 * @property {(url: string) => void} nav
 * @property {(s: any) => string} esc
 * @property {() => any} getMe
 * @property {(u: any) => void} setMe
 */

/** @type {{contact: string, operator: string, hosting: string}|null} */ let site = null;
/** @param {Ctx} c */
async function siteInfo(c) { return site || (site = await c.api('/api/site').catch(() => ({ contact: '', operator: '', hosting: '' }))); }

/** @param {Ctx} c @param {string} s */
const q = (c, s) => /** @type {any} */ (c.view.querySelector(s));

function safeNext() {
  const next = new URLSearchParams(location.search).get('next');
  return next && /^\/(?!\/)/.test(next) ? next : null;
}

const showPw = `<button type="button" class="link" data-show>Show</button>`;
/** @param {HTMLElement} root */
function wireShow(root) {
  root.querySelectorAll('[data-show]').forEach((b) => {
    /** @type {HTMLElement} */ (b).onclick = () => {
      const i = /** @type {HTMLInputElement} */ (b.previousElementSibling);
      i.type = i.type === 'password' ? 'text' : 'password';
      b.textContent = i.type === 'password' ? 'Show' : 'Hide';
    };
  });
}

// ---------- join / log in ----------------------------------------------------

/** @param {Ctx} c @param {'join'|'login'} mode */
export function auth(c, mode) {
  const join = mode === 'join';
  c.view.className = 'page narrow';
  document.title = (join ? 'Join' : 'Log in') + ' · Roman';
  c.view.innerHTML = `<form class="form" id="f" novalidate>
    <h1>${join ? 'Join Roman' : 'Welcome back'}</h1>
    <p class="dim">${join ? 'A handle and a password. No email, no tracking.' : 'Log in with your handle.'}</p>
    <label for="h">Handle</label>
    <input id="h" autocomplete="username" autocapitalize="none" spellcheck="false" maxlength="20" placeholder="${join ? '3–20 letters, digits or _' : ''}" required>
    <label for="pw">Password</label>
    <span class="pw"><input id="pw" type="password" autocomplete="${join ? 'new-password' : 'current-password'}" placeholder="${join ? 'At least 10 characters' : ''}" required>${showPw}</span>
    ${join ? `<label class="check"><input type="checkbox" id="adult"><span>I am 16 or older</span></label>
    <label class="check"><input type="checkbox" id="terms"><span>I accept the <a class="link" href="/terms" target="_blank">terms</a> and have read the <a class="link" href="/privacy" target="_blank">privacy notice</a></span></label>` : ''}
    <p class="err" id="err" role="alert"></p>
    <button class="pill big wide" type="submit">${join ? 'Create account' : 'Log in'}</button>
    <p class="switch">${join ? 'Already have an account? <a class="link" href="/login">Log in</a>' : 'New here? <a class="link" href="/join">Join</a> · <a class="link" href="/recover">Forgot your password?</a>'}</p>
  </form>`;
  wireShow(c.view);
  q(c, '#h').focus();
  q(c, '#f').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    const btn = q(c, '#f button[type=submit]');
    btn.disabled = true;
    q(c, '#err').textContent = '';
    try {
      const body = { handle: q(c, '#h').value.trim(), password: q(c, '#pw').value };
      if (join) Object.assign(body, { adult: q(c, '#adult').checked, terms: q(c, '#terms').checked });
      const j = await c.api(join ? '/api/signup' : '/api/login', body);
      c.setMe(j.user);
      if (j.restored) c.toast('Welcome back. Your account deletion is cancelled and everything is visible again.');
      const go = safeNext() || (join ? `/u/${j.user.handle}?edit` : '/');
      if (join && j.codes) showCodes(c, j.codes, 'Your account is ready', go);
      else if (go.startsWith('/develop')) location.href = go;
      else c.nav(go);
    } catch (err) {
      q(c, '#err').textContent = /** @type {Error} */ (err).message;
      btn.disabled = false;
    }
  };
}

/** Recovery codes, shown once. @param {Ctx} c @param {string[]} codes @param {string} title @param {string} next */
function showCodes(c, codes, title, next) {
  c.view.className = 'page narrow';
  document.title = 'Recovery codes · Roman';
  const txt = `Roman recovery codes for @${c.getMe()?.handle}\nEach code resets your password once. Keep them somewhere safe.\n\n${codes.join('\n')}\n`;
  c.view.innerHTML = `<div class="form">
    <h1>${c.esc(title)}</h1>
    <p>These <b>recovery codes</b> are the only way back in if you forget your password, because there is no email. Each works once. They are shown only now.</p>
    <ol class="codes num">${codes.map((x) => `<li>${c.esc(x)}</li>`).join('')}</ol>
    <p class="pacts"><button class="pill ghost" id="dl">Download as text</button><button class="pill ghost" id="cp">Copy</button></p>
    <label class="check"><input type="checkbox" id="kept"><span>I have saved them</span></label>
    <button class="pill big wide" id="go" disabled>Continue</button>
  </div>`;
  q(c, '#dl').onclick = () => {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([txt], { type: 'text/plain' }));
    a.download = `roman-recovery-${c.getMe()?.handle}.txt`;
    a.click();
    q(c, '#kept').checked = true;
    q(c, '#go').disabled = false;
  };
  q(c, '#cp').onclick = async () => { await navigator.clipboard.writeText(txt).catch(() => {}); c.toast('Copied'); };
  q(c, '#kept').onchange = () => { q(c, '#go').disabled = !q(c, '#kept').checked; };
  q(c, '#go').onclick = () => (next.startsWith('/develop') ? (location.href = next) : c.nav(next));
}

/** @param {Ctx} c */
export function recover(c) {
  c.view.className = 'page narrow';
  document.title = 'Recover your account · Roman';
  c.view.innerHTML = `<form class="form" id="f" novalidate>
    <h1>Forgot your password?</h1>
    <p class="dim">Use one of the recovery codes you saved when you joined. Each code works once.</p>
    <label for="h">Handle</label><input id="h" autocomplete="username" autocapitalize="none" spellcheck="false" maxlength="20">
    <label for="code">Recovery code</label><input id="code" autocomplete="off" autocapitalize="none" spellcheck="false" placeholder="xxxx-xxxx-xxxx" class="num">
    <label for="pw">New password</label><span class="pw"><input id="pw" type="password" autocomplete="new-password" placeholder="At least 10 characters">${showPw}</span>
    <p class="err" id="err" role="alert"></p>
    <button class="pill big wide" type="submit">Set the new password</button>
    <p class="note faint">Lost the codes as well? Then the account can't be recovered: there is no email to prove it's yours. The site's operator can reset it only if you can show it's yours another way (see <a class="link" href="/privacy">privacy</a> for the contact).</p>
  </form>`;
  wireShow(c.view);
  q(c, '#h').focus();
  q(c, '#f').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    try {
      const j = await c.api('/api/recover', { handle: q(c, '#h').value.trim(), code: q(c, '#code').value, password: q(c, '#pw').value });
      c.setMe(j.user);
      c.toast(`Password changed. ${j.codesLeft} recovery code${j.codesLeft === 1 ? '' : 's'} left${j.codesLeft < 3 ? ': make new ones in Settings' : ''}.`);
      c.nav('/settings');
    } catch (err) { q(c, '#err').textContent = /** @type {Error} */ (err).message; }
  };
}

// ---------- settings ---------------------------------------------------------

/** @param {Ctx} c */
export async function settings(c) {
  const me = c.getMe();
  c.view.className = 'page narrow';
  document.title = 'Settings · Roman';
  c.view.innerHTML = `<div class="form settings">
    <h1>Settings</h1>
    <p class="dim">Logged in as <a class="link" href="/u/${c.esc(me.handle)}">@${c.esc(me.handle)}</a> · <a class="link" href="/u/${c.esc(me.handle)}?edit">edit profile</a></p>

    <h2 class="sec">Password</h2>
    <form id="pwf"><label for="cur">Current password</label><span class="pw"><input id="cur" type="password" autocomplete="current-password">${showPw}</span>
      <label for="nw">New password</label><span class="pw"><input id="nw" type="password" autocomplete="new-password" placeholder="At least 10 characters">${showPw}</span>
      <p class="err" id="perr" role="alert"></p><button class="pill ghost" type="submit">Change password</button>
      <p class="note faint">Changing it logs out your other devices.</p></form>

    <h2 class="sec">Recovery codes</h2>
    <p class="dim">Your way back in if you forget the password. Making new ones cancels the old ones.</p>
    <form id="rcf"><label for="rcp">Password</label><span class="pw"><input id="rcp" type="password" autocomplete="current-password">${showPw}</span>
      <p class="err" id="rcerr" role="alert"></p><button class="pill ghost" type="submit">Make new codes</button></form>

    <h2 class="sec">Telescope</h2>
    <p class="dim">Which mark the app wears on this device. <a class="link" href="/pfp">Make a profile picture with it →</a></p>
    <div class="scopes" role="radiogroup" aria-label="Telescope">${Object.entries(SCOPES).map(([k, v]) => `<button type="button" role="radio" data-scope="${k}" aria-checked="${scope() === k}"><img src="${v.icon}" alt="" width="40" height="40"><span>${v.name}</span></button>`).join('')}</div>

    <h2 class="sec">Your data</h2>
    <p class="dim">Everything stored about your account (profile, posts and their recipes, comments, likes, follows, activity) as one JSON file.</p>
    <p><a class="pill ghost" href="/api/me/export" download>Download my data</a></p>

    <h2 class="sec">Devices</h2>
    <p class="pacts"><button class="pill ghost" id="others">Log out other devices</button><button class="pill ghost" id="out">Log out</button></p>

    ${me.admin ? `<h2 class="sec">Moderation</h2><p><a class="link" href="/admin">Open reports →</a></p>
    <form id="rf"><label for="rh">Reset someone's password (handle)</label><input id="rh" autocapitalize="none"><p class="err" id="rerr" role="alert"></p><button class="pill ghost" type="submit">Reset</button></form>` : ''}

    <h2 class="sec danger-sec">Delete account</h2>
    <p class="dim">Your profile, posts, comments, likes and follows disappear at once and are removed for good after 7 days. Logging in during those 7 days cancels it.</p>
    <form id="df"><label for="dp">Password</label><span class="pw"><input id="dp" type="password" autocomplete="current-password">${showPw}</span>
      <p class="err" id="derr" role="alert"></p><button class="pill danger" type="submit" id="dbtn">Delete my account</button></form>
  </div>`;
  wireShow(c.view);
  q(c, '#pwf').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    try {
      const j = await c.api('/api/password', { current: q(c, '#cur').value, new: q(c, '#nw').value });
      q(c, '#perr').textContent = '';
      q(c, '#cur').value = q(c, '#nw').value = '';
      c.toast(j.ok);
    } catch (err) { q(c, '#perr').textContent = /** @type {Error} */ (err).message; }
  };
  q(c, '#rcf').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    try {
      const j = await c.api('/api/recovery-codes', { password: q(c, '#rcp').value });
      showCodes(c, j.codes, 'New recovery codes', '/settings');
    } catch (err) { q(c, '#rcerr').textContent = /** @type {Error} */ (err).message; }
  };
  c.view.querySelectorAll('[data-scope]').forEach((b) => {
    /** @type {HTMLElement} */ (b).onclick = () => {
      setScope(/** @type {HTMLElement} */ (b).dataset.scope || 'roman');
      c.view.querySelectorAll('[data-scope]').forEach((x) => x.setAttribute('aria-checked', String(x === b)));
    };
  });
  q(c, '#others').onclick = async () => { const j = await c.api('/api/sessions/end', {}); c.toast(j.ok); };
  q(c, '#out').onclick = async () => { await c.api('/api/logout', {}); c.setMe(null); c.nav('/'); };
  if (q(c, '#rf')) {
    q(c, '#rf').onsubmit = async (/** @type {Event} */ e) => {
      e.preventDefault();
      try {
        const j = await c.api('/api/admin/reset', { handle: q(c, '#rh').value.trim() });
        q(c, '#rerr').innerHTML = `<span class="dim">New password for @${c.esc(q(c, '#rh').value)}: </span><code>${c.esc(j.password)}</code>`;
      } catch (err) { q(c, '#rerr').textContent = /** @type {Error} */ (err).message; }
    };
  }
  const dbtn = q(c, '#dbtn');
  q(c, '#df').onsubmit = async (/** @type {Event} */ e) => {
    e.preventDefault();
    if (!dbtn.dataset.armed) { // second click, no dialog
      dbtn.dataset.armed = '1';
      dbtn.textContent = 'Click again to delete';
      setTimeout(() => { dbtn.dataset.armed = ''; dbtn.textContent = 'Delete my account'; }, 4000);
      return;
    }
    try {
      const j = await c.api('/api/account/delete', { password: q(c, '#dp').value });
      c.setMe(null);
      const when = new Date(j.deleteAt).toLocaleDateString(undefined, { day: 'numeric', month: 'long' });
      c.view.innerHTML = `<div class="form"><h1>Account deleted</h1><p>Everything is hidden now and will be removed for good on <b>${when}</b>.</p><p class="dim">Changed your mind? <a class="link" href="/login">Log in</a> before then and it all comes back.</p></div>`;
    } catch (err) { q(c, '#derr').textContent = /** @type {Error} */ (err).message; dbtn.dataset.armed = ''; dbtn.textContent = 'Delete my account'; }
  };
}

// ---------- report -----------------------------------------------------------

const REASONS = [['spam', 'Spam or advertising'], ['abuse', 'Harassment or hate'], ['illegal', 'Illegal content'],
  ['privacy', "Someone's personal information"], ['misleading', 'Presents simulated data as real'], ['other', 'Something else']];

/** A small sheet to report a post or a comment. @param {Ctx} c @param {'post'|'comment'} kind @param {string} id */
export function report(c, kind, id) {
  if (!c.getMe()) { c.nav('/login?next=' + encodeURIComponent(location.pathname)); return; }
  document.getElementById('reportSheet')?.remove();
  const d = document.createElement('div');
  d.id = 'reportSheet';
  d.className = 'sheet';
  d.setAttribute('role', 'dialog');
  d.setAttribute('aria-label', 'Report');
  d.innerHTML = `<form class="form report"><div class="sheet-head"><h2>Report this ${kind}</h2><button type="button" class="link" data-close>Close · Esc</button></div>
    <fieldset>${REASONS.map(([k, t], i) => `<label class="check"><input type="radio" name="r" value="${k}" ${i ? '' : 'checked'}><span>${t}</span></label>`).join('')}</fieldset>
    <label for="rn">Anything to add? (optional)</label><textarea id="rn" rows="2" maxlength="500"></textarea>
    <p class="err" role="alert"></p><button class="pill" type="submit">Send report</button>
    <p class="note faint">A moderator decides. The author is not told who reported.</p></form>`;
  document.body.append(d);
  const close = () => d.remove();
  /** @type {HTMLElement} */ (d.querySelector('[data-close]')).onclick = close;
  d.onkeydown = (e) => { if (e.key === 'Escape') close(); };
  /** @type {HTMLFormElement} */ (d.querySelector('form')).onsubmit = async (e) => {
    e.preventDefault();
    const r = /** @type {HTMLInputElement} */ (d.querySelector('input[name=r]:checked')).value;
    try {
      const j = await c.api('/api/report', { kind, target: id, reason: r, note: /** @type {HTMLTextAreaElement} */ (d.querySelector('#rn')).value });
      close();
      c.toast(j.ok);
    } catch (err) { /** @type {HTMLElement} */ (d.querySelector('.err')).textContent = /** @type {Error} */ (err).message; }
  };
  /** @type {HTMLInputElement} */ (d.querySelector('input[name=r]')).focus();
}

// ---------- moderator queue --------------------------------------------------

/** @param {Ctx} c */
export async function admin(c) {
  c.view.className = 'page narrow wide';
  document.title = 'Reports · Roman';
  if (!c.getMe()?.admin) { c.view.innerHTML = '<div class="empty"><p>Moderators only.</p></div>'; return; }
  const load = async () => {
    const j = await c.api('/api/admin/reports').catch(() => ({ reports: [] }));
    const rs = j.reports || [];
    c.view.innerHTML = `<div class="head"><h1>Reports</h1></div>
      ${rs.length ? `<ol class="reports">${rs.map((/** @type {any} */ r) => `<li data-id="${r.id}">
        <p><b>${c.esc(r.reasonText)}</b> <span class="faint">· ${r.kind} by @${c.esc(r.author)} · ${r.count} report${r.count === 1 ? '' : 's'} · first from @${c.esc(r.by)}</span></p>
        <p class="ctext"><a class="link" href="${r.link}">${c.esc(r.text)}</a></p>${r.note ? `<p class="dim">“${c.esc(r.note)}”</p>` : ''}
        <p class="pacts"><input class="why" placeholder="Reason shown to the author (optional)" maxlength="300"><button class="pill small danger" data-a="hidden">Remove</button><button class="pill ghost small" data-a="dismissed">Keep</button></p></li>`).join('')}</ol>`
    : '<div class="empty"><p>No open reports.</p></div>'}`;
    c.view.querySelectorAll('[data-a]').forEach((b) => {
      /** @type {HTMLElement} */ (b).onclick = async () => {
        const li = /** @type {HTMLElement} */ (b.closest('li'));
        await c.api('/api/admin/reports/' + li.dataset.id, { action: /** @type {HTMLElement} */ (b).dataset.a, why: /** @type {HTMLInputElement} */ (li.querySelector('.why')).value });
        load();
      };
    });
  };
  await load();
}

// ---------- about, privacy, terms --------------------------------------------

/** @param {Ctx} c */
export function about(c) {
  c.view.className = 'page narrow wide prose';
  document.title = 'About · Roman';
  c.view.innerHTML = `<h1>About</h1>
  <p>Roman turns real data from NASA's <b>Nancy Grace Roman Space Telescope</b> into colour pictures. You pick a patch of sky, choose how each filter's light becomes colour, and the picture is yours to download or share.</p>
  <h2 class="sec">Where the data comes from</h2>
  <p>Every picture starts from the public level-3 images in the <a class="link" href="https://mast.stsci.edu">Mikulski Archive for Space Telescopes</a> (MAST) at STScI. Roman sees in infrared, beyond what eyes can see, so its pictures have no "true" colours: each filter gets a colour, from blue for the shortest wavelength to red for the longest, and you can change that.</p>
  <p>The server downloads only the image arrays it needs and keeps a cache. Nothing is uploaded by you: a post is a <i>recipe</i> (which data, which settings), and the server renders it.</p>
  <h2 class="sec">How a picture is made</h2>
  <ol><li>Remove the sky's glow and fill hot pixels.</li><li>Set black and white points for each filter, and an exposure.</li><li>Stretch the brightness (asinh), so faint nebulae and bright stars both show.</li><li>Mix the filters into colour.</li><li>Optional: smooth noise, sharpen, remove stars, warmth, vignette.</li></ol>
  <p>The editor's Geek mode shows each step's equation.</p>
  <h2 class="sec">Credit</h2>
  <p>Data: NASA, STScI. This is an independent project, not affiliated with NASA or STScI. <a class="link" href="https://github.com/umarbektokyo/roman">Source code</a> (MIT).</p>`;
}

/** @param {Ctx} c */
export async function privacy(c) {
  const s = await siteInfo(c);
  c.view.className = 'page narrow wide prose';
  document.title = 'Privacy · Roman';
  const who = s.contact ? `${c.esc(s.operator || 'The operator')}, <a class="link" href="mailto:${c.esc(s.contact)}">${c.esc(s.contact)}</a>` : '<span class="warn">not set yet (the operator still has to add a contact)</span>';
  c.view.innerHTML = `<h1>Privacy</h1>
  <p class="dim">Version ${'2026-12-09'}. Short and complete: this is everything.</p>
  <h2 class="sec">Who is responsible</h2><p>${who}.</p>
  <h2 class="sec">What we store, and why</h2>
  <table class="kvt"><thead><tr><th>Data</th><th>Why</th><th>Legal basis</th><th>Kept</th></tr></thead><tbody>
    <tr><td>Handle, password (only as a PBKDF2 hash)</td><td>Logging in</td><td>Contract</td><td>Until you delete the account</td></tr>
    <tr><td>Display name, bio (optional)</td><td>Your profile</td><td>Contract</td><td>Until you change or delete them</td></tr>
    <tr><td>Posts (recipe and rendered image), comments, likes, follows</td><td>The service itself</td><td>Contract</td><td>Until you delete them or the account</td></tr>
    <tr><td>Recovery codes (only as hashes)</td><td>Getting back in without email</td><td>Contract</td><td>Until used, replaced or the account is deleted</td></tr>
    <tr><td>When you accepted the terms, and that you confirmed being 16+</td><td>Proof of consent</td><td>Legal obligation</td><td>Until the account is deleted</td></tr>
    <tr><td>One cookie, <code>roman_s</code> (signed, HttpOnly)</td><td>Keeping you logged in</td><td>Strictly necessary</td><td>90 days unused</td></tr>
    <tr><td>IP address</td><td>Rate limits against abuse</td><td>Legitimate interest</td><td>In memory only, about an hour; never written to disk</td></tr>
    <tr><td>Reports you send</td><td>Moderation</td><td>Legal obligation (EU DSA)</td><td>6 months after the report is closed</td></tr>
  </tbody></table>
  <p>No email address, no analytics, no advertising, no trackers, and no requests from your browser to anyone else: fonts and code come from this site. Your telescope choice and editor settings stay in your browser (local storage) and are never sent.</p>
  <h2 class="sec">Who else sees it</h2><p>Your handle, name, bio, posts, comments, likes and follows are public on this site, as on any social site. Nothing is sold or shared. The site runs on a server ${s.hosting ? 'in ' + c.esc(s.hosting) : '(location not stated yet)'} and is reached through Cloudflare, which carries the traffic and sees IP addresses as any network provider does.</p>
  <h2 class="sec">Your rights</h2>
  <ul><li><b>See and take your data</b>: Settings → Your data → Download (a JSON file).</li>
  <li><b>Correct it</b>: edit your profile at any time.</li>
  <li><b>Delete it</b>: Settings → Delete account. Hidden at once, removed for good after 7 days (logging in cancels).</li>
  <li><b>Object or complain</b>: write to the contact above, or to your data protection authority.</li></ul>
  <h2 class="sec">Children</h2><p>Accounts are for people 16 and older. Looking at the gallery needs no account.</p>`;
}

/** @param {Ctx} c */
export function terms(c) {
  c.view.className = 'page narrow wide prose';
  document.title = 'Terms · Roman';
  c.view.innerHTML = `<h1>Terms</h1>
  <p class="dim">Version 2026-12-09. Plain words.</p>
  <h2 class="sec">The service</h2><p>Roman is a free, independent site for making and sharing pictures from public telescope data. It comes as is, with no guarantee it is always up or that pictures are scientifically accurate. It is not affiliated with NASA or STScI.</p>
  <h2 class="sec">Your account</h2><p>You must be 16 or older. Keep your password and recovery codes safe: without email there is no other way to prove the account is yours. One person, one account; no automated sign-ups.</p>
  <h2 class="sec">What you post</h2><p>The data is public (NASA, STScI) and the credit stays on every picture. Your recipe and title are yours; by posting you let this site show them and let others remix the recipe. Titles and comments must not be spam, harassment, hate, illegal, or someone else's personal information, and must not pass simulated data off as real.</p>
  <h2 class="sec">Moderation</h2><p>Anyone logged in can report a post or comment. A moderator may remove it and tells the author why on the post. Repeated or serious abuse can close an account. If you disagree with a decision, write to the contact on the <a class="link" href="/privacy">privacy page</a>.</p>
  <h2 class="sec">Leaving</h2><p>You can delete your account at any time in Settings. The operator may end the service; you will be able to download your data first.</p>`;
}
