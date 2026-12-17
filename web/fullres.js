// @ts-check
// Full-resolution export in the browser: the server's own Go code
// (core/fullres, cmd/romanwasm) compiled to WebAssembly. It downloads the
// cells under the crop from NASA's archive over this computer's connection
// and writes the PNG in pieces, so nothing large goes through our server.

/** @type {Promise<void>|undefined} */ let ready;
const v = new URL(import.meta.url).searchParams.get('v') || '';
const G = /** @type {any} */ (globalThis);

/** Load the exporter once (about 3 MB). */
function load() {
  if (ready) return ready;
  ready = (async () => {
    if (!G.Go) {
      await new Promise((res, rej) => {
        const s = document.createElement('script');
        s.src = `/wasm/wasm_exec.js?v=${v}`;
        s.onload = res;
        s.onerror = () => rej(new Error('could not load the exporter'));
        document.head.append(s);
      });
    }
    const go = new G.Go();
    const { instance } = await WebAssembly.instantiateStreaming(fetch(`/wasm/fullres.wasm?v=${v}`), go.importObject);
    go.run(instance); // returns when the page goes; the functions stay
    for (let i = 0; i < 50 && !G.romanFullRes; i++) await new Promise((r) => setTimeout(r, 20));
    if (!G.romanFullRes) throw new Error('the exporter did not start');
  })();
  ready.catch(() => { ready = undefined; });
  return ready;
}

/**
 * Render a plan from /api/fullres with a recipe. Resolves to the PNG.
 * @param {any} plan @param {any} recipe @param {(frac: number, stage: string) => void} onProgress
 * @returns {Promise<Blob>}
 */
export async function render(plan, recipe, onProgress) {
  onProgress(0, 'loading the exporter');
  await load();
  /** @type {Uint8Array[]} */ const parts = [];
  await G.romanFullRes(JSON.stringify(plan), JSON.stringify(recipe), (/** @type {Uint8Array} */ b) => parts.push(b), onProgress);
  return new Blob(/** @type {BlobPart[]} */ (parts), { type: 'image/png' });
}

/** Stop a running export (between files and strips of rows). */
export function cancel() { G.romanFullResCancel?.(); }
