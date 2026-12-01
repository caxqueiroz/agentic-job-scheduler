import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { App } from "../App";
import { JobSummarySchema, StatsBucket } from "../gen/ajs/v1/insights_pb";
import { backend, transportFor, validToken, type Backend } from "../test/backend";
import { renderApp as renderWithProviders } from "../test/render";
import { localDayKey } from "../time";

function Probe() {
  const l = useLocation();
  return <output data-testid="url">{l.pathname + l.search}</output>;
}

function open(b: Backend, path = "/insights") {
  sessionStorage.setItem("ajs.token", validToken);
  return renderWithProviders(
    <>
      <App makeTransport={transportFor(b)} />
      <Probe />
    </>,
    { initialEntries: [path] },
  );
}

const url = () => screen.getByTestId("url").textContent ?? "";
const day = 86_400_000;
const spanDays = (req: { from?: { seconds: bigint }; to?: { seconds: bigint } }) => Math.round(((Number(req.to?.seconds) - Number(req.from?.seconds)) * 1000) / day);

const trendCards = ["Runs", "Success rate", "Duration", "Late runs", "Cost"];

describe("InsightsPage", () => {
  it("has an Insights item in the rail that links to /insights", async () => {
    open(backend(), "/");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    const link = within(nav).getByRole("link", { name: "Insights" });
    expect(link).toHaveAttribute("href", "/insights");
    await userEvent.click(link);
    expect(await screen.findByRole("heading", { name: "Insights", level: 1 })).toBeInTheDocument();
  });

  it("asks for the run stats of the job, by day, in the browser's zone", async () => {
    const b = backend({ jobSummaries: [create(JobSummarySchema, { name: "digest" })] });
    open(b, "/insights?job=digest");
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalled());
    const req = b.getRunStats.mock.calls[0][0];
    expect(req.jobName).toBe("digest");
    expect(req.bucket).toBe(StatsBucket.DAY);
    expect(req.timeZone).not.toBe("");
    expect(spanDays(req)).toBe(30);
  });

  it("changing the range to 7d updates the URL and asks again", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(1));
    await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Range" }), "7d");
    await waitFor(() => expect(url()).toContain("range=7d"));
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(2));
    expect(spanDays(b.getRunStats.mock.calls[1][0])).toBe(7);
  });

  it("choosing a job puts it in the URL and asks for its stats", async () => {
    const b = backend({ jobSummaries: [create(JobSummarySchema, { name: "digest" }), create(JobSummarySchema, { name: "report" })] });
    open(b);
    const select = await screen.findByRole("combobox", { name: "Job" });
    await within(select).findByRole("option", { name: "report" });
    await userEvent.selectOptions(select, "report");
    await waitFor(() => expect(url()).toContain("job=report"));
    await waitFor(() => expect(b.getRunStats.mock.calls.some((c) => c[0].jobName === "report")).toBe(true));
  });

  it("a range with no runs says so in each trend card, with no NaN", async () => {
    open(backend({ runStats: { buckets: [] } }));
    for (const name of trendCards) {
      const card = (await screen.findByRole("heading", { name, level: 2 })).closest("section") as HTMLElement;
      expect(await within(card).findByText("No runs in this range")).toBeInTheDocument();
    }
    expect(screen.getByRole("main").textContent).not.toMatch(/NaN|Infinity/);
  });

  it("a job the server does not know shows No job named ghost", async () => {
    open(backend({ insightsError: new ConnectError("job not found", Code.NotFound) }), "/insights?job=ghost");
    expect(await screen.findByText("No job named ghost")).toBeInTheDocument();
    // The job select still shows the job of the URL.
    expect(screen.getByRole("combobox", { name: "Job" })).toHaveValue("ghost");
  });

  it("the Runs header says 1 run, not 1 runs", async () => {
    open(backend({ runStats: { buckets: [{ succeeded: 1 }], total: { succeeded: 1 } } }));
    const runs = (await screen.findByRole("heading", { name: "Runs", level: 2 })).closest("section") as HTMLElement;
    expect(await within(runs).findByText(/^1 run$/)).toBeInTheDocument();
  });

  it("the success rate shows a decimal when some run failed, and the cost is exact", async () => {
    open(backend({ runStats: { buckets: [{ succeeded: 1316, failed: 4, costPusd: 120_000n }], total: { succeeded: 1316, failed: 4, costPusd: 120_000n } } }));
    const rate = (await screen.findByRole("heading", { name: "Success rate", level: 2 })).closest("section") as HTMLElement;
    expect(await within(rate).findByText("99.7% of 1320 finished")).toBeInTheDocument();
    const cost = (await screen.findByRole("heading", { name: "Cost", level: 2 })).closest("section") as HTMLElement;
    // The job Overview's exact formatter, never 1.2e-7.
    expect(await within(cost).findByText("$0.00000012")).toBeInTheDocument();
    // The chart's table (its tooltip and axis format) has no exponent either.
    const table = await within(cost).findByRole("table", { name: "Cost in dollars" });
    expect(table.textContent).toContain("$0.00000012");
    expect(screen.getByRole("main").textContent).not.toMatch(/\de-\d/);
  });

  it("a job name the server refuses (InvalidArgument) shows No job named Bad Name", async () => {
    open(backend({ insightsError: new ConnectError("invalid job name", Code.InvalidArgument) }), "/insights?job=Bad%20Name");
    expect(await screen.findByText("No job named Bad Name")).toBeInTheDocument();
    // No card shows the error.
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Failures by cause" })).not.toBeInTheDocument());
    expect(screen.queryByText(/invalid job name/)).not.toBeInTheDocument();
  });

  it("without a job, an InvalidArgument is an error, not an unknown job", async () => {
    open(backend({ insightsError: new ConnectError("bad time zone", Code.InvalidArgument) }));
    expect((await screen.findAllByText(/bad time zone/)).length).toBeGreaterThan(0);
    expect(screen.queryByText(/No job named/)).not.toBeInTheDocument();
  });

  it("a reversed custom range shows the message and sends no request", async () => {
    const b = backend();
    open(b, "/insights?range=custom&from=2026-11-10&to=2026-11-01");
    expect(await screen.findByText(/from date is after the to date/)).toBeInTheDocument();
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenCalled());
    expect(b.getRunStats).not.toHaveBeenCalled();
    expect(screen.getByLabelText("From")).toHaveValue("2026-11-10");
    expect(screen.getByLabelText("To")).toHaveValue("2026-11-01");
  });

  it("choosing Custom keeps the current window and shows the date fields", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(1));
    await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Range" }), "custom");
    await waitFor(() => expect(url()).toMatch(/range=custom&from=\d{4}-\d\d-\d\d&to=\d{4}-\d\d-\d\d/));
    // The fields hold the 30-day window that was on screen: today and the
    // 29 days before it.
    const now = new Date();
    expect(screen.getByLabelText("From")).toHaveValue(localDayKey(new Date(now.getFullYear(), now.getMonth(), now.getDate() - 29)));
    expect(screen.getByLabelText("To")).toHaveValue(localDayKey(now));
  });
});
