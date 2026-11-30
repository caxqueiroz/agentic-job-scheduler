import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { App } from "../App";
import { HolidaySchema } from "../gen/ajs/v1/calendar_pb";
import { ScheduledJobSchema, type ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { backend, transportFor, validToken, type Backend } from "../test/backend";
import { renderApp } from "../test/render";
import { zoneTime } from "../time";

const local = (y: number, m: number, d: number, h = 0, min = 0) => new Date(y, m - 1, d, h, min);

function Probe() {
  const l = useLocation();
  return <output data-testid="url">{l.pathname + l.search}</output>;
}

function open(b: Backend, path = "/schedules?date=2026-12-15") {
  sessionStorage.setItem("ajs.token", validToken);
  return renderApp(
    <>
      <App makeTransport={transportFor(b)} />
      <Probe />
    </>,
    { initialEntries: [path] },
  );
}

type Over = { zone?: string; paused?: boolean; pauseNote?: string; calendar?: string; warning?: string; times?: Date[]; next?: Date; holidays?: [string, string][]; description?: string };

function sj(job: string, o: Over = {}): ScheduledJob {
  return create(ScheduledJobSchema, {
    schedule: create(JobScheduleSchema, {
      jobName: job,
      timezone: o.zone ?? "UTC",
      paused: o.paused ?? false,
      pauseNote: o.pauseNote ?? "",
      calendar: o.calendar ?? "",
      coverageWarning: o.warning ?? "",
      description: o.description ?? `Rule of ${job}`,
      nextRunTimes: o.next ? [timestampFromMs(o.next.getTime())] : [],
    }),
    runTimes: (o.times ?? []).map((t) => timestampFromMs(t.getTime())),
    holidays: (o.holidays ?? []).map(([date, name]) => create(HolidaySchema, { date, name })),
  });
}

const day = (label: string) => screen.findByRole("group", { name: label });

describe("SchedulesPage", () => {
  it("Next run is the schedule's next run, not the first time of the viewed month", async () => {
    const next = new Date(Date.now() + 3 * 86_400_000 + 3_600_000);
    // Viewing a month far from now: the window holds a time, the next run is another.
    open(backend({ scheduledJobs: [sj("nightly", { times: [local(2027, 2, 10, 10)], next })] }), "/schedules?date=2027-02-15");
    const row = (await screen.findByRole("link", { name: "nightly" })).closest("tr") as HTMLElement;
    expect(within(row).getByText(/^in 3d/)).toBeInTheDocument();
  });

  it("Next run is empty without a next run", async () => {
    open(backend({ scheduledJobs: [sj("nightly", { times: [local(2027, 2, 10, 10)] })] }), "/schedules?date=2027-02-15");
    const row = (await screen.findByRole("link", { name: "nightly" })).closest("tr") as HTMLElement;
    expect(within(row).queryByText(/^in /)).not.toBeInTheDocument();
  });

  it("month view shows runs on their days and shades holidays", async () => {
    const b = backend({
      scheduledJobs: [
        sj("nightly", { zone: "Pacific/Kiritimati", calendar: "br", times: [local(2026, 12, 10, 10)], holidays: [["2026-12-25", "Christmas"]] }),
      ],
    });
    open(b);
    expect(await screen.findByRole("heading", { name: "December 2026" })).toBeInTheDocument();
    const d10 = await day("Thu, Dec 10, 2026");
    const link = await within(d10).findByRole("link", { name: "10:00 nightly" });
    expect(link).toHaveAttribute("href", "/jobs/nightly");
    expect(link.parentElement).toHaveAttribute("title", expect.stringContaining(zoneTime(local(2026, 12, 10, 10), "Pacific/Kiritimati")));
    expect(link.parentElement).toHaveAttribute("title", expect.stringContaining("UTC"));
    const xmas = await day("Fri, Dec 25, 2026");
    expect(within(xmas).getByText("br: Christmas")).toBeInTheDocument();
    expect(xmas).toHaveAttribute("title", expect.stringContaining("br: Christmas"));
    expect(xmas).toHaveAttribute("data-holiday", "true");
    expect(d10).not.toHaveAttribute("data-holiday");
    // Days of the neighbouring months are dimmed and empty.
    expect(await day("Mon, Nov 30, 2026")).toHaveAttribute("data-outside", "true");
  });

  it("+N more expands a busy day", async () => {
    const times = [8, 9, 10, 11, 12, 13].map((h) => local(2026, 12, 10, h));
    open(backend({ scheduledJobs: [sj("busy", { times })] }));
    const d = await day("Thu, Dec 10, 2026");
    expect(await within(d).findAllByRole("link")).toHaveLength(4);
    await userEvent.click(within(d).getByRole("button", { name: "+2 more" }));
    expect(within(d).getAllByRole("link")).toHaveLength(6);
    expect(within(d).queryByRole("button", { name: "+2 more" })).not.toBeInTheDocument();
  });

  it("next and previous move the window and the URL", async () => {
    const b = backend();
    open(b);
    await screen.findByRole("heading", { name: "December 2026" });
    expect(b.listSchedules).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole("button", { name: "Next month" }));
    await screen.findByRole("heading", { name: "January 2027" });
    expect(screen.getByTestId("url")).toHaveTextContent("/schedules?date=2027-01-01");
    await waitFor(() => expect(b.listSchedules).toHaveBeenCalledTimes(2));
    const req = b.listSchedules.mock.calls[1][0];
    expect(timestampDate(req.from!)).toEqual(local(2027, 1, 1));
    expect(timestampDate(req.to!)).toEqual(local(2027, 2, 1));
    await userEvent.click(screen.getByRole("button", { name: "Previous month" }));
    await screen.findByRole("heading", { name: "December 2026" });
    await userEvent.click(screen.getByRole("button", { name: "Today" }));
    expect(screen.getByTestId("url")).not.toHaveTextContent("date=");
  });

  it("week view lists 7 days", async () => {
    open(backend({ scheduledJobs: [sj("nightly", { times: [local(2026, 12, 3, 10)] })] }), "/schedules?date=2026-12-03");
    await userEvent.click(await screen.findByRole("radio", { name: "Week" }));
    expect(await screen.findByRole("heading", { name: "Nov 30 – Dec 6, 2026" })).toBeInTheDocument();
    expect(screen.getByTestId("url")).toHaveTextContent("view=week");
    expect(await screen.findAllByRole("group", { name: /, 2026$/ })).toHaveLength(7);
    expect(await within(await day("Thu, Dec 3, 2026")).findByRole("link", { name: "10:00 nightly" })).toBeInTheDocument();
  });

  it("all schedules table shows paused state and coverage warning", async () => {
    open(
      backend({
        scheduledJobs: [
          sj("nightly", { calendar: "br", times: [local(2026, 12, 20, 10)], next: new Date(Date.now() + 86_400_000), warning: "calendar br runs out" }),
          sj("weekly", { paused: true, pauseNote: "holiday freeze" }),
        ],
      }),
    );
    const table = await screen.findByRole("table", { name: "All schedules" });
    const nightly = within(table).getByRole("link", { name: "nightly" }).closest("tr") as HTMLElement;
    expect(within(nightly).getByText("Active")).toBeInTheDocument();
    expect(within(nightly).getByText("Rule of nightly")).toBeInTheDocument();
    expect(within(nightly).getByText("br")).toBeInTheDocument();
    expect(within(nightly).getByTitle("calendar br runs out")).toBeInTheDocument();
    expect(within(nightly).getByText(/^in /)).toBeInTheDocument();
    const weekly = within(table).getByRole("link", { name: "weekly" }).closest("tr") as HTMLElement;
    expect(within(weekly).getByText(/Paused/)).toHaveTextContent("holiday freeze");
  });

  it("opening /schedules?view=week&date=2026-12-03 restores the view", async () => {
    const b = backend();
    open(b, "/schedules?view=week&date=2026-12-03");
    expect(await screen.findByRole("heading", { name: "Nov 30 – Dec 6, 2026" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Week" })).toBeChecked();
    await waitFor(() => expect(b.listSchedules).toHaveBeenCalledTimes(1));
    expect(timestampDate(b.listSchedules.mock.calls[0][0].from!)).toEqual(local(2026, 11, 30));
  });

  it("shows an agenda of the days with runs on a phone", async () => {
    window.innerWidth = 500;
    open(backend({ scheduledJobs: [sj("nightly", { times: [local(2026, 12, 10, 10)], holidays: [["2026-12-25", "Christmas"]] })] }));
    expect(await screen.findByRole("heading", { name: "Thu, Dec 10, 2026" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "10:00 nightly" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Fri, Dec 25, 2026" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Fri, Dec 11, 2026" })).not.toBeInTheDocument();
    expect(screen.queryAllByRole("group", { name: /, 2026$/ })).toHaveLength(0);
  });
});
