import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { afterEach } from "vitest";

// findBy and waitFor wait up to 5 s (default 1 s): the first render of a page
// loads its lazy chunk, which is slow while the whole suite runs in parallel.
configure({ asyncUtilTimeout: 5000 });

// React Flow measures its container; jsdom has no layout.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

// cmdk scrolls the active item into view; jsdom has no layout to do it.
Element.prototype.scrollIntoView ??= () => {};

// jsdom has no matchMedia; next-themes and Chakra read the system colour scheme
// and the breakpoints. The stub answers width queries from window.innerWidth
// (jsdom: 1024, a desktop), so a test goes narrow by setting innerWidth.
function mediaMatches(query: string): boolean {
  // Chakra's breakpoints are in rem (48rem is md).
  const m = /\((min|max)-width:\s*([\d.]+)(px|r?em)\)/.exec(query);
  if (!m) {
    return false;
  }
  const px = Number(m[2]) * (m[3] === "px" ? 1 : 16);
  return m[1] === "min" ? window.innerWidth >= px : window.innerWidth <= px;
}
if (!window.matchMedia) {
  window.matchMedia = (query: string): MediaQueryList =>
    ({
      matches: mediaMatches(query),
      media: query,
      onchange: null,
      addEventListener() {},
      removeEventListener() {},
      addListener() {},
      removeListener() {},
      dispatchEvent: () => false,
    }) as MediaQueryList;
}

const desktopWidth = window.innerWidth;

afterEach(() => {
  cleanup();
  window.innerWidth = desktopWidth;
  sessionStorage.clear();
  localStorage.clear();
  document.documentElement.classList.remove("light", "dark");
  document.documentElement.style.colorScheme = "";
});
