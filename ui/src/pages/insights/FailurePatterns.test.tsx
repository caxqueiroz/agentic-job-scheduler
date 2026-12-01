import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { App } from "../../App";
import { FailureClass } from "../../gen/ajs/v1/run_pb";
import { backend, transportFor, validToken, type Backend } from "../../test/backend";
import { renderApp } from "../../test/render";
import { rgb, rootToken } from "../../test/style";

// A fixed week, so the days and the links do not depend on today.
const week = "/insights?range=custom&from=2026-11-01&to=2026-11-07";
const at = (y: number, m: number, d: number) => timestampFromMs(new Date(y, m - 1, d).getTime());

function open(b: Backend, path = week) {
  sessionStorage.setItem("ajs.token", validToken);
  return renderApp(<App makeTransport={transportFor(b)} />, { initialEntries: [path] });
}

const cards = ["Failures by job and day", "Failures by hour of week", "Failure calendar", "Failures by cause"];

async function section() {
  return within(await screen.findByRole("region", { name: "Failure patterns" }));
}

describe("FailurePatterns", () => {
  it("asks for the failure stats of the range and the job in the browser's zone", async () => {
    const b = backend();
    open(b, `${week}&job=job-a`);
    await waitFor(() => expect(b.getFailureStats).toHaveBeenCalledTimes(1));
    const req = b.getFailureStats.mock.calls[0][0];
    expect(req.jobName).toBe("job-a");
    expect(Number(req.from?.seconds) * 1000).toBe(new Date(2026, 10, 1).getTime());
    expect(Number(req.to?.seconds) * 1000).toBe(new Date(2026, 10, 8).getTime());
    expect(req.timeZone).not.toBe("");
  });

  it("links a job and day cell to that job's failed runs of the day", async () => {
    const b = backend({
      failureStats: {
        byJobDay: [
          { jobName: "job-a", day: at(2026, 11, 3), failed: 2 },
          { jobName: "job-b", day: at(2026, 11, 5), failed: 1 },
        ],
        total: 3,
      },
    });
    open(b);
    const s = await section();
    const cell = await s.findByRole("link", { name: "job-a, 2026-11-03: 2 failed" });
    expect(cell).toHaveAttribute("href", "/runs?job=job-a&status=failed&after=2026-11-03T00%3A00&before=2026-11-04T00%3A00");
    expect(s.getByRole("link", { name: "job-b, 2026-11-05: 1 failed" })).toBeInTheDocument();
    // The calendar day sums every job and opens that day's failed runs.
    expect(s.getByRole("link", { name: "2026-11-03: 2 failed" })).toHaveAttribute(
      "href",
      "/runs?status=failed&after=2026-11-03T00%3A00&before=2026-11-04T00%3A00",
    );
  });

  it("shades cells on a red ramp from the failed colour, the maximum solid", async () => {
    const b = backend({
      failureStats: {
        byJobDay: [
          { jobName: "job-a", day: at(2026, 11, 3), failed: 8 },
          { jobName: "job-a", day: at(2026, 11, 4), failed: 1 },
        ],
        total: 9,
      },
    });
    open(b);
    const s = await section();
    expect(await s.findByRole("link", { name: "job-a, 2026-11-03: 8 failed" })).toHaveAttribute("data-step", "4");
    expect(s.getByRole("link", { name: "job-a, 2026-11-04: 1 failed" })).toHaveAttribute("data-step", "1");
    expect(s.getByTitle("job-a, 2026-11-05: 0 failed")).toHaveAttribute("data-step", "0");
    // Calendar day numbers stay readable on the red: white on the solid
    // step, the normal text colour on lighter ones, never the link blue.
    const linkBlue = rootToken("--chakra-colors-link").trim();
    expect(linkBlue).toMatch(/^#/);
    expect(getComputedStyle(s.getByRole("link", { name: "2026-11-03: 8 failed" })).color).toBe("rgb(255, 255, 255)");
    const light = getComputedStyle(s.getByRole("link", { name: "2026-11-04: 1 failed" })).color;
    expect(light).not.toBe(rgb(linkBlue));
    expect(light).not.toBe("rgb(255, 255, 255)");
    const css = Array.from(document.styleSheets)
      .flatMap((x) => Array.from(x.cssRules).map((r) => r.cssText))
      .join("\n");
    expect(css).toMatch(/\[data-step="4"\][^{]*\{[^}]*background:\s*var\(--chakra-colors-state-failed-solid\)/);
    expect(css).toMatch(/\[data-step="1"\][^{]*\{[^}]*color-mix\(in srgb, var\(--chakra-colors-state-failed-solid\) 40%/);
    // Zero is a slate grey apart from the card in both themes, not the card's own colour.
    expect(css).toMatch(/\[data-step="0"\][^{]*\{[^}]*background:\s*rgb\(226, 232, 240\)/);
    expect(css).toMatch(/\.dark [^{]*\[data-step="0"\][^{]*\{[^}]*background:\s*rgb\(51, 65, 85\)/);
  });

  it("weekly ranges sum each job's days into weeks that open that week's failed runs", async () => {
    // Over 120 days: the range is shown by week. 2026-01-05 is a Monday.
    const b = backend({
      failureStats: {
        byJobDay: [
          { jobName: "job-a", day: at(2026, 1, 6), failed: 2 },
          { jobName: "job-a", day: at(2026, 1, 9), failed: 3 },
        ],
        total: 5,
      },
    });
    open(b, "/insights?range=custom&from=2026-01-05&to=2026-06-30");
    const s = await section();
    expect(await s.findByRole("heading", { name: "Failures by job and week" })).toBeInTheDocument();
    expect(await s.findByRole("link", { name: "job-a, week of 2026-01-05: 5 failed" })).toHaveAttribute(
      "href",
      "/runs?job=job-a&status=failed&after=2026-01-05T00%3A00&before=2026-01-12T00%3A00",
    );
  });

  it("shows the hour of week counts on hover and to screen readers, without links", async () => {
    const b = backend({ failureStats: { byHourOfWeek: [{ weekday: 0, hour: 9, failed: 4 }], total: 4 } });
    open(b);
    const s = await section();
    const card = (await s.findByRole("heading", { name: "Failures by hour of week" })).closest("section") as HTMLElement;
    expect(await within(card).findByRole("img", { name: "Mon 09:00: 4 failed" })).toHaveAttribute("title", "Mon 09:00: 4 failed");
    // Zero cells keep their hover count but are not announced.
    expect(within(card).getByTitle("Mon 10:00: 0 failed")).not.toHaveAttribute("role");
    expect(within(card).getAllByRole("img")).toHaveLength(1);
    expect(within(card).queryAllByRole("link")).toHaveLength(0);
  });

  it("links each cause bar to the failed runs of that class in the range", async () => {
    const b = backend({
      failureStats: {
        byClass: [
          { failureClass: FailureClass.TIMEOUT, failed: 5 },
          { failureClass: FailureClass.RATE_LIMIT, failed: 2 },
        ],
        total: 7,
      },
    });
    open(b, `${week}&job=job-a`);
    const s = await section();
    const bar = await s.findByRole("link", { name: "timeout: 5 failed" });
    const href = bar.getAttribute("href") ?? "";
    expect(href).toBe("/runs?job=job-a&status=failed&class=timeout&after=2026-11-01T00%3A00&before=2026-11-08T00%3A00");
    expect(s.getByRole("link", { name: "rate limit: 2 failed" })).toHaveAttribute("href", expect.stringContaining("class=rate_limit"));
  });

  it("shows failures of unknown cause as a bar that opens the range's failed runs, with no class", async () => {
    const b = backend({
      failureStats: {
        byClass: [
          { failureClass: FailureClass.TIMEOUT, failed: 3 },
          { failureClass: FailureClass.UNSPECIFIED, failed: 2 },
        ],
        total: 5,
      },
    });
    open(b, `${week}&job=job-a`);
    const s = await section();
    const bar = await s.findByRole("link", { name: "unknown cause: 2 failed" });
    expect(bar).toBeVisible();
    expect(bar).toHaveAttribute("href", "/runs?job=job-a&status=failed&after=2026-11-01T00%3A00&before=2026-11-08T00%3A00");
    expect(bar.getAttribute("href")).not.toContain("class=");
  });

  it("is never blank when every failure has an unknown cause", async () => {
    const b = backend({ failureStats: { byClass: [{ failureClass: FailureClass.UNSPECIFIED, failed: 4 }], total: 4 } });
    open(b);
    const s = await section();
    const card = (await s.findByRole("heading", { name: "Failures by cause" })).closest("section") as HTMLElement;
    expect(await within(card).findByRole("link", { name: "unknown cause: 4 failed" })).toBeInTheDocument();
    expect(within(card).getByText("unknown cause")).toBeVisible();
  });

  it("says how many failures are still being classified", async () => {
    const b = backend({ failureStats: { byClass: [{ failureClass: FailureClass.TIMEOUT, failed: 1 }], unclassified: 3, total: 4 } });
    open(b);
    const s = await section();
    expect(await s.findByText("3 still being classified")).toBeInTheDocument();
  });

  it("with no failures says so in all four cards", async () => {
    const b = backend({ failureStats: { total: 0 } });
    open(b);
    const s = await section();
    for (const title of cards) {
      const card = (await s.findByRole("heading", { name: title })).closest("section") as HTMLElement;
      expect(within(card).getByText("No failures in this range")).toBeInTheDocument();
    }
    expect(s.getAllByText("No failures in this range")).toHaveLength(4);
  });

  it("renders nothing for a job the server does not know", async () => {
    const b = backend({ insightsError: new ConnectError("no job", Code.NotFound) });
    open(b, `${week}&job=ghost`);
    expect(await screen.findByText("No job named ghost")).toBeInTheDocument();
    await waitFor(() => expect(b.getFailureStats).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole("region", { name: "Failure patterns" })).not.toBeInTheDocument());
    expect(screen.getAllByText("No job named ghost")).toHaveLength(1);
  });
});
