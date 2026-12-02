import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { App } from "../App";
import { FailureClass, RunStatus, RunTrigger } from "../gen/ajs/v1/run_pb";
import { backend, renderApp, run, t0, transportFor, validToken } from "../test/backend";
import { renderApp as renderWithProviders } from "../test/render";
import { rgb, rootToken, underlinesOnFocus } from "../test/style";

const id = (n: number) => `${String(n).repeat(8)}-0000-0000-0000-00000000000${n}`;

describe("RunsPage", () => {
  it("keeps an old link from a Home tile: status, after and late reach the request", async () => {
    const b = backend();
    renderApp(b, "/runs?status=failed&after=2026-11-30T10%3A00&late=1");
    await waitFor(() =>
      expect(b.listRuns).toHaveBeenCalledWith(
        expect.objectContaining({ statuses: [RunStatus.FAILED], late: true, createdAfter: expect.anything() }),
      ),
    );
    expect(await screen.findByRole("button", { name: /State · 1/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Late" })).toHaveAttribute("aria-pressed", "true");
    // A custom range opens its two inputs, set from the link.
    const field = (await screen.findByLabelText("Created after")) as HTMLInputElement;
    await waitFor(() => expect(field.value).toBe("2026-11-30T10:00"));
  });

  it("sends failureClasses from ?class=", async () => {
    const b = backend();
    renderApp(b, "/runs?class=timeout&class=rate_limit");
    await waitFor(() =>
      expect(b.listRuns).toHaveBeenCalledWith(
        expect.objectContaining({ failureClasses: [FailureClass.TIMEOUT, FailureClass.RATE_LIMIT] }),
      ),
    );
  });

  it("?class=unspecified (an unknown cause, from Insights) is sent and clearable, but not in the Cause menu", async () => {
    const b = backend();
    renderApp(b, "/runs?status=failed&class=unspecified");
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ failureClasses: [FailureClass.UNSPECIFIED] })));
    const cause = await screen.findByRole("button", { name: /Cause · 1/ });
    await userEvent.click(cause);
    const items = await screen.findAllByRole("menuitemcheckbox");
    expect(items.map((i) => i.textContent)).not.toContainEqual(expect.stringMatching(/unspecified|unknown/i));
    await userEvent.keyboard("{Escape}");
    await userEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ failureClasses: [] })));
  });

  it("choosing a cause puts ?class= in the URL and sends failureClasses", async () => {
    function Probe() {
      const l = useLocation();
      return <output data-testid="url">{l.pathname + l.search}</output>;
    }
    const b = backend();
    sessionStorage.setItem("ajs.token", validToken);
    renderWithProviders(
      <>
        <App makeTransport={transportFor(b)} />
        <Probe />
      </>,
      { initialEntries: ["/runs"] },
    );
    await screen.findByText("1 runs");
    await userEvent.click(screen.getByRole("button", { name: "Cause" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /timeout/i }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ failureClasses: [FailureClass.TIMEOUT] })));
    expect(screen.getByTestId("url").textContent).toBe("/runs?class=timeout");
    expect(await screen.findByRole("button", { name: /Cause · 1/ })).toBeInTheDocument();
  });

  it("shows the Jobs | Runs tabs with Runs selected", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByRole("tab", { name: "Runs" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Jobs" })).toHaveAttribute("href", "/jobs");
  });

  it("hides the Runs heading visually under the tab bar but keeps it for readers", async () => {
    renderApp(backend(), "/runs");
    const h1 = await screen.findByRole("heading", { level: 1, name: "Runs" });
    expect(getComputedStyle(h1.parentElement!).position).toBe("absolute");
  });

  it("has no Apply button; filters apply at once and Clear filters resets", async () => {
    const b = backend({ runs: [run({ status: RunStatus.FAILED }), run({ id: id(4), status: RunStatus.SUCCEEDED })] });
    renderApp(b, "/runs");
    expect(await screen.findByText("2 runs")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Apply" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "State" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /failed/ }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [RunStatus.FAILED] })));
    expect(await screen.findByRole("button", { name: /State · 1/ })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    await userEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [] })));
  });

  it("filters by trigger and by a time range", async () => {
    const b = backend();
    renderApp(b, "/runs");
    await screen.findByText("1 runs");
    await userEvent.click(screen.getByRole("button", { name: "Trigger" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /webhook/ }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ triggers: [RunTrigger.WEBHOOK] })));
    await userEvent.keyboard("{Escape}");
    await userEvent.click(screen.getByRole("button", { name: /Time range/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Last 24 hours" }));
    await waitFor(() => {
      const req = b.listRuns.mock.calls.at(-1)?.[0];
      expect(req?.createdAfter).toBeDefined();
    });
  });

  it("filters by job name with a debounce", async () => {
    const b = backend();
    renderApp(b, "/runs");
    await userEvent.type(await screen.findByRole("searchbox", { name: "Filter by job" }), "dig");
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "dig" })));
  });

  it("shows the table columns, a state badge, and opens a run on a row click", async () => {
    const b = backend({
      runs: [
        run({
          status: RunStatus.FAILED,
          startedAt: timestampFromMs(t0),
          finishedAt: timestampFromMs(t0 + 90_000),
          lateAt: timestampFromMs(t0 - 180_000),
        }),
      ],
    });
    renderApp(b, "/runs");
    const table = await screen.findByRole("table", { name: "Runs" });
    for (const h of ["State", "Run", "Job", "Trigger", "Started", "Duration", "Late"]) {
      expect(within(table).getByRole("columnheader", { name: h })).toBeInTheDocument();
    }
    expect(within(table).getByText("failed")).toBeInTheDocument();
    expect(within(table).getByText(/^late \d+m/)).toBeInTheDocument();
    expect(within(table).getByText("v2")).toBeInTheDocument();
    expect(within(table).getByText(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)).toBeInTheDocument();
    await userEvent.click(within(table).getByText("manual"));
    await waitFor(() => expect(screen.queryByRole("table", { name: "Runs" })).not.toBeInTheDocument());
  });

  it("disables Newer and Older on a single page and changes the page size", async () => {
    const all = [1, 2, 3].map((n) => run({ id: id(n), status: RunStatus.SUCCEEDED, finishedAt: timestampFromMs(t0 + 1000) }));
    const b = backend({ runs: all });
    renderApp(b, "/runs");
    await screen.findByText("3 runs");
    expect(screen.getByText("Page 1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Newer/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: /Older/ })).toBeDisabled();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Rows per page" }), "100");
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ pageSize: 100 })));
  });

  it("pages with Older and Newer", async () => {
    const all = Array.from({ length: 30 }, (_, i) =>
      run({ id: `${String(i).padStart(8, "0")}-0000-0000-0000-000000000000`, status: RunStatus.SUCCEEDED }),
    );
    renderApp(backend({ runs: all }), "/runs");
    await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Rows per page" }), "25");
    await screen.findByText("25+ runs");
    await userEvent.click(screen.getByRole("button", { name: /Older/ }));
    expect(await screen.findByText("Page 2")).toBeInTheDocument();
    expect(await screen.findByText("5 runs")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Newer/ }));
    expect(await screen.findByText("Page 1")).toBeInTheDocument();
  });

  it("shows Live while the list polls", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByText("Live")).toBeInTheDocument();
  });
});

describe("RunsBrowser on the job's Runs tab", () => {
  const other = run({ id: "cccccccc-0000-0000-0000-000000000003", jobName: "other" });

  it("sends jobName on every request and hides the job search", async () => {
    const b = backend({ runs: [run(), other] });
    renderApp(b, "/jobs/digest/runs");
    expect(await screen.findByRole("link", { name: "11111111" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "cccccccc" })).not.toBeInTheDocument();
    expect(screen.queryByRole("searchbox", { name: "Filter by job" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "State" })).toBeInTheDocument();
    for (const [req] of b.listRuns.mock.calls) {
      expect(req.jobName).toBe("digest");
    }
  });

  it("applies a state filter in the URL, still with jobName, and keeps the version", async () => {
    const b = backend({
      runs: [run({ status: RunStatus.FAILED }), run({ id: "dddddddd-0000-0000-0000-000000000004", status: RunStatus.SUCCEEDED })],
    });
    renderApp(b, "/jobs/digest/runs?version=1");
    await screen.findByRole("link", { name: "dddddddd" });
    await userEvent.click(screen.getByRole("button", { name: "State" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /failed/ }));
    await waitFor(() => expect(screen.queryByRole("link", { name: "dddddddd" })).not.toBeInTheDocument());
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [RunStatus.FAILED] }));
    const tabs = screen.getByRole("navigation", { name: "Job pages" });
    expect(within(tabs).getByRole("link", { name: "Runs" })).toHaveAttribute("href", "/jobs/digest/runs?version=1");
  });

  it("ignores a job query in the URL", async () => {
    const b = backend({ runs: [run(), other] });
    renderApp(b, "/jobs/digest/runs?job=other");
    expect(await screen.findByRole("link", { name: "11111111" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "cccccccc" })).not.toBeInTheDocument();
  });
});

describe("runs table style", () => {
  it("underlines its links on keyboard focus, like every app link", async () => {
    renderApp(backend(), "/runs");
    const table = await screen.findByRole("table", { name: "Runs" });
    const runLink = await within(table).findByRole("link", { name: "11111111" });
    expect(underlinesOnFocus(runLink)).toBe(true);
    expect(underlinesOnFocus(within(table).getByRole("link", { name: "digest" }))).toBe(true);
  });

  it("heads its columns like DataTable and right-aligns Duration", async () => {
    renderApp(backend({ runs: [run({ startedAt: timestampFromMs(t0), finishedAt: timestampFromMs(t0 + 5_000) })] }), "/runs");
    const table = await screen.findByRole("table", { name: "Runs" });
    const head = within(table).getByRole("columnheader", { name: "Duration" });
    expect(getComputedStyle(head).fontSize).toBe("12px");
    expect(getComputedStyle(head).fontWeight).toBe("600");
    expect(getComputedStyle(head).backgroundColor).toBe(rgb(rootToken("--chakra-colors-bg-subtle")));
    expect(getComputedStyle(head).textAlign).toBe("right");
    expect(getComputedStyle(within(table).getByText("5.0s")).textAlign).toBe("right");
  });
});
