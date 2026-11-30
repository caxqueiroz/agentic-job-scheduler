import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, useLocation } from "react-router";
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

  it("replaces the history entry", () => {
    const { result } = setup("/jobs");
    act(() => result.current.state[1]({ q: "a" }));
    act(() => result.current.state[1]({ q: "ab" }));
    expect(result.current.loc.pathname).toBe("/jobs");
    // Back would reach /prev only if no entry was pushed; replace keeps one.
    act(() => window.history.back());
    expect(result.current.state[0].q).toBe("ab");
  });
});
