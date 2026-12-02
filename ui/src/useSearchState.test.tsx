import { act, render, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { createMemoryRouter, MemoryRouter, RouterProvider, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { useSearchState } from "./useSearchState";

const defaults = { q: "", status: "all" };

function setup(entry: string) {
  const wrapper = ({ children }: { children: ReactNode }) => (
    <MemoryRouter initialEntries={["/prev", entry]}>{children}</MemoryRouter>
  );
  return renderHook(
    () => ({ state: useSearchState(defaults), loc: useLocation() }),
    { wrapper },
  );
}

describe("useSearchState", () => {
  it("reads the initial values from the URL, defaults for the rest", () => {
    const { result } = setup("/jobs?q=nightly");
    expect(result.current.state[0]).toEqual({ q: "nightly", status: "all" });
  });

  it("writes a changed value to the URL", () => {
    const { result } = setup("/jobs");
    act(() => result.current.state[1]({ q: "nightly" }));
    expect(result.current.loc.search).toBe("?q=nightly");
    expect(result.current.state[0].q).toBe("nightly");
  });

  it("removes a param set back to its default", () => {
    const { result } = setup("/jobs?q=nightly&status=failed");
    act(() => result.current.state[1]({ q: "" }));
    expect(result.current.loc.search).toBe("?status=failed");
    act(() => result.current.state[1]({ status: "all" }));
    expect(result.current.loc.search).toBe("");
  });

  it("replaces the history entry instead of pushing one", async () => {
    let set: (patch: Partial<typeof defaults>) => void = () => {};
    function Probe() {
      set = useSearchState(defaults)[1];
      return null;
    }
    const router = createMemoryRouter([{ path: "*", element: <Probe /> }], {
      initialEntries: ["/prev", "/jobs"],
      initialIndex: 1,
    });
    render(<RouterProvider router={router} />);

    await act(async () => set({ q: "a" }));
    expect(router.state.historyAction).toBe("REPLACE");
    await act(async () => set({ q: "ab" }));
    expect(router.state.location.search).toBe("?q=ab");

    // Two changes added no entries: one step back leaves /jobs.
    await act(async () => router.navigate(-1));
    expect(router.state.location.pathname).toBe("/prev");
  });
});
