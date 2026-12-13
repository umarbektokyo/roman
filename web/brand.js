// @ts-check
// The mark follows the telescope: Roman's silver primary with its six struts, or Webb's 18 hexagonal
// mirrors. People pick one in Settings; the editor shows the open data's own.

/** @type {Record<string, {name: string, icon: string}>} */
export const SCOPES = {
  roman: { name: 'Nancy Grace Roman', icon: '/icon.svg' },
  webb: { name: 'James Webb', icon: '/icon-webb.svg' },
};

/** The telescope picked on this device. */
export function scope() { return localStorage.getItem('scope') === 'webb' ? 'webb' : 'roman'; }

/** @param {string} s */
export function setScope(s) { localStorage.setItem('scope', s in SCOPES ? s : 'roman'); applyBrand(); }

/** Point the header mark and the tab icon at a telescope's mark. @param {string} [s] */
export function applyBrand(s = scope()) {
  const icon = (SCOPES[s] || SCOPES.roman).icon;
  document.querySelectorAll('.brand img').forEach((i) => { /** @type {HTMLImageElement} */ (i).src = icon; });
  const l = /** @type {HTMLLinkElement|null} */ (document.querySelector('link[rel="icon"]'));
  if (l) l.href = icon;
}
