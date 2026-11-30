import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderApp } from "./test/render";
import { Loading } from "./ui/States";

// Each test gets a fresh module, so the "reload already asked" state of one
// test never leaks into the next.
async function load() {
  vi.resetModules();
  const chunks = await import("./chunkReload");
  const { PageBoundary } = await import("./ui/PageBoundary");
  return { ...chunks, PageBoundary };
}

const chunkMessage = "This page could not be loaded. The app was probably updated.";

function preloadError(): Event {
  const e = new Event("vite:preloadError", { cancelable: true });
  window.dispatchEvent(e);
  return e;
}

beforeEach(() => {
  // React reports errors caught by a boundary on console.error.
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("lazy page that fails to load", () => {
  it("shows the reload message and reloads on Reload", async () => {
    const { lazyPage, PageBoundary } = await load();
    const Broken = lazyPage(() => Promise.reject(new TypeError("Failed to fetch dynamically imported module: /assets/RunsPage-0ld.js")));
    const reload = vi.fn();
    renderApp(
      <PageBoundary resetKey="/runs" reload={reload}>
        <Suspense fallback={<Loading />}>
          <Broken />
        </Suspense>
      </PageBoundary>,
    );
    expect(await screen.findByText(chunkMessage)).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(chunkMessage);
    await userEvent.click(screen.getByRole("button", { name: "Reload" }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("shows the page again once the route changes", async () => {
    const { lazyPage, PageBoundary } = await load();
    const Broken = lazyPage(() => Promise.reject(new TypeError("Failed to fetch dynamically imported module")));
    const Fine = lazyPage(() => Promise.resolve(() => <p>Jobs page</p>));
    function Routes() {
      const [path, setPath] = useState("/runs");
      return (
        <>
          <button type="button" onClick={() => setPath("/jobs")}>
            Jobs
          </button>
          <PageBoundary resetKey={path} reload={vi.fn()}>
            <Suspense fallback={<Loading />}>{path === "/runs" ? <Broken /> : <Fine />}</Suspense>
          </PageBoundary>
        </>
      );
    }
    renderApp(<Routes />);
    expect(await screen.findByText(chunkMessage)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Jobs" }));
    expect(await screen.findByText("Jobs page")).toBeInTheDocument();
    expect(screen.queryByText(chunkMessage)).not.toBeInTheDocument();
  });

  it("names other page errors as errors, not as an update", async () => {
    const { PageBoundary } = await load();
    function Throws(): never {
      throw new Error("boom");
    }
    renderApp(
      <PageBoundary resetKey="/runs" reload={vi.fn()}>
        <Throws />
      </PageBoundary>,
    );
    expect(await screen.findByText("This page hit an error.")).toBeInTheDocument();
    expect(screen.queryByText(chunkMessage)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reload" })).toBeInTheDocument();
  });
});

describe("vite:preloadError", () => {
  it("reloads once, then lets the error through", async () => {
    const { installPreloadReload, reloadGuardKey } = await load();
    const reload = vi.fn();
    const uninstall = installPreloadReload(reload);
    try {
      expect(preloadError().defaultPrevented).toBe(true);
      expect(reload).toHaveBeenCalledTimes(1);
      expect(sessionStorage.getItem(reloadGuardKey)).not.toBeNull();

      // Still failing after the reload: no second reload.
      expect(preloadError().defaultPrevented).toBe(false);
      expect(reload).toHaveBeenCalledTimes(1);
    } finally {
      uninstall();
    }
  });

  it("does not reload again after a reload that did not help", async () => {
    const { installPreloadReload, reloadGuardKey } = await load();
    sessionStorage.setItem(reloadGuardKey, "1");
    const reload = vi.fn();
    const uninstall = installPreloadReload(reload);
    try {
      expect(preloadError().defaultPrevented).toBe(false);
      expect(reload).not.toHaveBeenCalled();
    } finally {
      uninstall();
    }
  });

  it("clears the guard when a page loads after the reload, so a later update reloads again", async () => {
    const { lazyPage, reloadGuardKey } = await load();
    sessionStorage.setItem(reloadGuardKey, "1");
    const Fine = lazyPage(() => Promise.resolve(() => <p>Runs page</p>));
    renderApp(
      <Suspense fallback={<Loading />}>
        <Fine />
      </Suspense>,
    );
    expect(await screen.findByText("Runs page")).toBeInTheDocument();
    expect(sessionStorage.getItem(reloadGuardKey)).toBeNull();
  });

  it("keeps the guard when a page loads while the reload is under way", async () => {
    const { installPreloadReload, lazyPage, reloadGuardKey } = await load();
    const uninstall = installPreloadReload(vi.fn());
    try {
      preloadError();
      const Fine = lazyPage(() => Promise.resolve(() => <p>Runs page</p>));
      renderApp(
        <Suspense fallback={<Loading />}>
          <Fine />
        </Suspense>,
      );
      expect(await screen.findByText("Runs page")).toBeInTheDocument();
      expect(sessionStorage.getItem(reloadGuardKey)).not.toBeNull();
    } finally {
      uninstall();
    }
  });
});
