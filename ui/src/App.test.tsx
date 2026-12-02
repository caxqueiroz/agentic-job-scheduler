import { act, screen, waitFor, within } from "@testing-library/react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RunStatus, RunTrigger } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import {
  backend,
  job,
  t0,
  renderApp,
  run,
  validToken,
} from "./test/backend";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";

describe("sign-in", () => {
  it("rejects a bad token and signs in with a good one, showing the namespace", async () => {
    const b = backend({ namespace: "team-blue" });
    renderApp(b, "/jobs", false);
    const user = userEvent.setup();

    await user.type(await screen.findByLabelText("API token"), "ajs_wrong");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign-in failed: unknown token");
    expect(sessionStorage.getItem("ajs.token")).toBeNull();

    await user.clear(screen.getByLabelText("API token"));
    await user.type(screen.getByLabelText("API token"), validToken);
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("heading", { name: "Jobs" })).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "User menu" }));
    expect(await screen.findByText("team-blue")).toBeInTheDocument();
    expect(b.authHeaders).toContain(`Bearer ${validToken}`);
  });

  it("goes back to sign-in when the stored token is rejected", async () => {
    sessionStorage.setItem("ajs.token", "ajs_revoked");
    renderApp(backend(), "/jobs", false);
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });

  it("signs out", async () => {
    renderApp(backend(), "/jobs");
    await userEvent.click(await screen.findByRole("button", { name: "User menu" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Sign out" }));
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });
});

describe("sign-out", () => {
  it("does not show a held answer for one namespace to the next one signed in", async () => {
    let release = () => {};
    const held = new Promise<void>((r) => (release = r));
    let calls = 0;
    const b = backend({
      namespace: "alpha",
      jobs: [job("digest")],
      runs: [run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED })],
      holdListRuns: () => (calls++ === 0 ? held : undefined),
    });
    renderApp(b, "/runs");
    const user = userEvent.setup();
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledTimes(1));

    await user.click(await screen.findByRole("button", { name: "User menu" }));
    expect(await screen.findByText("alpha")).toBeInTheDocument();
    await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
    await user.type(await screen.findByLabelText("API token"), validToken);
    b.namespace = "beta";
    b.runs = [run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED })];
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    await user.click(await screen.findByRole("button", { name: "User menu" }));
    expect(await screen.findByText("beta")).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(await screen.findByRole("link", { name: "digest" })).toBeInTheDocument();

    act(() => release());
    const table = screen.getByRole("table");
    expect(await within(table).findByText("succeeded")).toBeInTheDocument();
    expect(within(table).queryByText("failed")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "aaaaaaaa" })).not.toBeInTheDocument();
  });
});

describe("job page", () => {
  it("opens the old /jobs/:name URL on the overview", async () => {
    renderApp(backend(), "/jobs/digest");
    expect(await screen.findByRole("heading", { name: "digest" })).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
  });

  it("links a run's job to the job page", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByRole("link", { name: "digest" })).toHaveAttribute("href", "/jobs/digest");
  });
});

describe("runs page", () => {
  it("filters by job and status and keeps the filters in the URL", async () => {
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED }),
      ],
    });
    renderApp(b, "/runs?job=digest");
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [] }));

    await userEvent.click(screen.getByRole("button", { name: "State" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /failed/ }));
    await waitFor(() =>
      expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [RunStatus.FAILED] })),
    );
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  // Two runs: aaaaaaaa failed, bbbbbbbb succeeded.
  const twoRuns = () => [
    run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED }),
    run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED }),
  ];

  it("shows the filtered runs when a filter is applied while the unfiltered list is loading", async () => {
    let release = () => {};
    const unfiltered = new Promise<void>((r) => (release = r));
    const b = backend({ runs: twoRuns(), holdListRuns: (req) => (req.statuses.length === 0 ? unfiltered : undefined) });
    renderApp(b, "/runs");
    await screen.findByRole("button", { name: "State" });
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledTimes(1));

    await userEvent.click(screen.getByRole("button", { name: "State" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /failed/ }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [RunStatus.FAILED] })));
    act(() => release());
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  it("shows Loading, not the old filter's runs, while the filtered list loads", async () => {
    let release = () => {};
    const filtered = new Promise<void>((r) => (release = r));
    const b = backend({ runs: twoRuns(), holdListRuns: (req) => (req.statuses.length > 0 ? filtered : undefined) });
    renderApp(b, "/runs");
    expect(await screen.findByRole("link", { name: "bbbbbbbb" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "State" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /failed/ }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [RunStatus.FAILED] })));
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();

    act(() => release());
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  it("shows each run's trigger and filters by it, keeping the filter in the URL", async () => {
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", trigger: RunTrigger.SCHEDULE }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002", trigger: RunTrigger.AGENT }),
      ],
    });
    renderApp(b, "/runs");
    const scheduled = (await screen.findByRole("link", { name: "aaaaaaaa" })).closest("tr")!;
    expect(within(scheduled).getByText("schedule")).toBeInTheDocument();
    expect(within(screen.getByRole("link", { name: "bbbbbbbb" }).closest("tr")!).getByText("agent")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Trigger" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: /agent/ }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ triggers: [RunTrigger.AGENT] })));
    await waitFor(() => expect(screen.queryByRole("link", { name: "aaaaaaaa" })).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "bbbbbbbb" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Trigger · 1" })).toBeInTheDocument();
  });

  it("reads the trigger filter from the URL", async () => {
    const b = backend();
    renderApp(b, "/runs?trigger=webhook&trigger=bogus");
    await screen.findByText("No runs.");
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ triggers: [RunTrigger.WEBHOOK] }));
    expect(screen.getByRole("button", { name: "Trigger · 1" })).toBeInTheDocument();
  });

  it("shows late by on a late run and nothing on an on-time run", async () => {
    vi.spyOn(Date, "now").mockReturnValue(t0 + 40 * 60_000);
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", lateAt: timestampFromMs(t0) }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002" }),
      ],
    });
    renderApp(b, "/runs");
    const late = (await screen.findByRole("link", { name: "aaaaaaaa" })).closest("tr")!;
    expect(within(late).getByText("late 40m")).toBeInTheDocument();
    expect(screen.getAllByText(/^late \d/)).toHaveLength(1);
  });

  it("filters on late runs, keeping late=1 in the URL", async () => {
    const b = backend();
    renderApp(b, "/runs");
    await screen.findByRole("link", { name: "11111111" });
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: false }));
    await userEvent.click(screen.getByRole("button", { name: "Late" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: true })));
    expect(screen.getByRole("button", { name: "Late" })).toHaveAttribute("aria-pressed", "true");
  });

  it("reads late=1 from the URL", async () => {
    const b = backend();
    renderApp(b, "/runs?late=1");
    await screen.findByRole("link", { name: "11111111" });
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: true }));
    expect(screen.getByRole("button", { name: "Late" })).toHaveAttribute("aria-pressed", "true");
  });

  it("sends the time filters as timestamps", async () => {
    const b = backend();
    renderApp(b, "/runs?after=2026-01-02T08:00");
    await screen.findByRole("link", { name: "11111111" });
    const req = b.listRuns.mock.lastCall![0];
    expect(req.createdAfter).toBeDefined();
    expect(req.createdBefore).toBeUndefined();
  });
});

describe("session expiry", () => {
  it("unauthenticatedSignsOut: a revoked token mid-session returns to sign-in", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderApp(backend(), `/runs/${runID}`);
    await screen.findByRole("heading", { level: 1 });
    // The token is revoked; the next poll fails with unauthenticated.
    sessionStorage.setItem("ajs.token", "ajs_revoked");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });
});

describe("shell pages", () => {
  it("lists Home, Jobs, Runs, Schedules and Calendars in the sidebar, in that order", async () => {
    renderApp(backend(), "/jobs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(["Home", "Jobs", "Runs", "Schedules", "Insights", "Calendars"]);
  });

  it("shows Home at / instead of redirecting to the jobs", async () => {
    renderApp(backend(), "/");
    expect(await screen.findByRole("heading", { name: "Home" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Jobs" })).not.toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Home" })).toHaveAttribute("aria-current", "page");
  });

  it("marks Home current only on exactly /", async () => {
    renderApp(backend(), "/jobs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Home" })).not.toHaveAttribute("aria-current");
  });

  it("shows the Schedules page at /schedules", async () => {
    renderApp(backend(), "/schedules");
    expect(await screen.findByRole("heading", { name: "Schedules" })).toBeInTheDocument();
  });

  it("shows the token name and scopes in the user menu", async () => {
    renderApp(backend({ tokenName: "ci-reader", scopes: [Scope.READ, Scope.RUN] }), "/jobs");
    await userEvent.click(await screen.findByRole("button", { name: "User menu" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("ci-reader")).toBeInTheDocument();
    expect(within(menu).getByText("read")).toBeInTheDocument();
    expect(within(menu).getByText("run")).toBeInTheDocument();
  });

  it("offers Home and Schedules in the command palette", async () => {
    renderApp(backend(), "/jobs");
    await userEvent.click(await screen.findByRole("button", { name: /^Search/ }));
    expect(await screen.findByRole("option", { name: "Home" })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "Schedules" })).toBeInTheDocument();
  });
});
