import { lazy, type ComponentType } from "react";

// After a redeploy, an open tab still asks for the old hashed chunks, which
// are gone. Vite then fires vite:preloadError: the app reloads once to get
// the new index.html. The sessionStorage guard stops a second reload when
// the reload did not help, so the error reaches PageBoundary instead.
export const reloadGuardKey = "ajs.chunkReload";

// Set once this page load has asked for a reload: a page that still loads
// in the meantime must not clear the guard, or a lasting failure would loop.
let reloading = false;

function guard(): Storage | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

// ChunkLoadError is a page's code failing to load (not a bug in the page).
export class ChunkLoadError extends Error {
  constructor(cause: unknown) {
    super("page chunk failed to load", { cause });
    this.name = "ChunkLoadError";
  }
}

// lazyPage is React.lazy for a page: a failed load becomes a ChunkLoadError,
// and a page that loads clears the reload guard, so a later update reloads
// again.
export function lazyPage(load: () => Promise<ComponentType>) {
  return lazy(() =>
    load().then(
      (Page) => {
        if (!reloading) {
          guard()?.removeItem(reloadGuardKey);
        }
        return { default: Page };
      },
      (err: unknown) => {
        throw new ChunkLoadError(err);
      },
    ),
  );
}

// installPreloadReload reloads the app on the first vite:preloadError and
// lets later ones through. It returns a function that removes the listener.
export function installPreloadReload(reload: () => void = () => window.location.reload()): () => void {
  const onError = (e: Event) => {
    const s = guard();
    if (!s || s.getItem(reloadGuardKey) !== null) {
      return;
    }
    s.setItem(reloadGuardKey, String(Date.now()));
    reloading = true;
    e.preventDefault();
    reload();
  };
  window.addEventListener("vite:preloadError", onError);
  return () => window.removeEventListener("vite:preloadError", onError);
}
