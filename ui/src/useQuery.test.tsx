import { act, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderApp } from "./test/render";
import { useQuery } from "./useQuery";

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  setHidden(false);
});

function setHidden(hidden: boolean) {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (hidden ? "hidden" : "visible") });
  document.dispatchEvent(new Event("visibilitychange"));
}

type Props = {
  k: string;
  fetcher: () => Promise<string>;
  pollMs?: (data: string | undefined) => number | null;
};

function Probe({ k, fetcher, pollMs }: Props) {
  const q = useQuery(k, fetcher, pollMs ? { pollMs } : {});
  return (
    <div>
      <p data-testid="data">{q.data ?? "none"}</p>
      <p data-testid="error">{q.error ?? "no error"}</p>
      <p data-testid="loading">{String(q.loading)}</p>
      <button onClick={q.reload}>reload</button>
    </div>
  );
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

const text = (id: string) => screen.getByTestId(id).textContent;

describe("useQuery", () => {
  it("pollsUntilPollMsReturnsNull", async () => {
    let n = 0;
    const fetcher = vi.fn(async () => `v${++n}`);
    // The data says finished on the third fetch.
    renderApp(<Probe k="poll" fetcher={fetcher} pollMs={(d) => (d === "v3" ? null : 5000)} />);
    await advance(0);
    expect(fetcher).toHaveBeenCalledTimes(1);
    await advance(5000);
    expect(fetcher).toHaveBeenCalledTimes(2);
    await advance(5000);
    expect(fetcher).toHaveBeenCalledTimes(3);
    await advance(50);
    expect(text("data")).toBe("v3");
    await advance(60_000);
    expect(fetcher).toHaveBeenCalledTimes(3);
  });

  it("pausesWhileHidden", async () => {
    const fetcher = vi.fn(async () => "x");
    renderApp(<Probe k="hidden" fetcher={fetcher} pollMs={() => 5000} />);
    await advance(0);
    expect(fetcher).toHaveBeenCalledTimes(1);
    await act(async () => setHidden(true));
    await advance(20_000);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("oldKeyResponseIsDropped", async () => {
    let resolveA: (v: string) => void = () => {};
    const fetchA = () => new Promise<string>((r) => (resolveA = r));
    const fetchB = async () => "B";
    function Switch() {
      const [k, setK] = useState("A");
      return (
        <>
          <button onClick={() => setK("B")}>switch</button>
          <Probe k={k} fetcher={k === "A" ? fetchA : fetchB} />
        </>
      );
    }
    renderApp(<Switch />);
    await advance(0);
    expect(text("loading")).toBe("true");
    await act(async () => screen.getByText("switch").click());
    await advance(0);
    expect(text("data")).toBe("B");
    await act(async () => resolveA("A"));
    await advance(0);
    expect(text("data")).toBe("B");
    expect(text("loading")).toBe("false");
  });

  it("reloadRefetches", async () => {
    let n = 0;
    const fetcher = vi.fn(async () => `v${++n}`);
    renderApp(<Probe k="reload" fetcher={fetcher} />);
    await advance(0);
    expect(text("data")).toBe("v1");
    await act(async () => screen.getByText("reload").click());
    await advance(0);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(text("data")).toBe("v2");
  });

  it("reportsErrorsAsMessages", async () => {
    renderApp(<Probe k="err" fetcher={() => Promise.reject(new Error("boom"))} />);
    await advance(0);
    expect(text("error")).toContain("boom");
    expect(text("loading")).toBe("false");
  });
});
