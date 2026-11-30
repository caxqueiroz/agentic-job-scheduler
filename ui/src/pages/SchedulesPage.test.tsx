import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { App } from "../App";
import { HolidaySchema } from "../gen/ajs/v1/calendar_pb";
import { ScheduledJobSchema, type ListSchedulesRequest, type ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { backend, transportFor, validToken, type Backend } from "../test/backend";
import { renderApp } from "../test/render";
import { localDayKey, zoneTime } from "../time";
import { jobHue } from "./scheduleCalendar";

const local = (y: number, m: number, d: number, h = 0, min = 0) => new Date(y, m - 1, d, h, min);

function Probe() {
  const l = useLocation();
  return <output data-testid="url">{l.pathname + l.search}</output>;
}

function open(b: Backend, path = "/schedules?view=month&date=2026-12-15") {
  sessionStorage.setItem("ajs.token", validToken);
  return renderApp(
    <>
      <App makeTransport={transportFor(b)} />
      <Probe />
    </>,
    { initialEntries: [path] },
  );
}

type Over = {
  zone?: string;
  paused?: boolean;
  pauseNote?: string;
  calendar?: string;
  warning?: string;
  times?: Date[];
  next?: Date;
  holidays?: [string, string][];
  description?: string;
  truncated?: boolean;
  dates?: string[];
};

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
    truncated: o.truncated ?? false,
    runDates: o.dates ?? [],
    holidays: (o.holidays ?? []).map(([date, name]) => create(HolidaySchema, { date, name })),
  });
}

const day = (label: string) => screen.findByRole("group", { name: label });

// windowCalls lists the requests made for the window starting at from.
const windowCalls = (b: Backend, from: Date): ListSchedulesRequest[] =>
  b.listSchedules.mock.calls.map((c) => c[0]).filter((r) => r.from && timestampDate(r.from).getTime() === from.getTime());

const card = (name: string) => screen.findByRole("article", { name });

describe("SchedulesPage", () => {
  describe("timeline", () => {
    const jobs = () => [
      sj("catalogue", {
        calendar: "br",
        description: "Every day at 05:00, business days only",
        times: [local(2026, 12, 15, 5), local(2026, 12, 16, 5), local(2026, 12, 16, 16), local(2026, 12, 16, 20)],
        holidays: [["2026-12-25", "Christmas"]],
      }),
      sj("busy", { times: [8, 9, 10, 11, 12, 13].map((h) => local(2026, 12, 17, h)) }),
      sj("digest", {
        truncated: true,
        times: [local(2026, 12, 15, 0, 0), local(2026, 12, 15, 0, 1)],
        dates: ["2026-12-15", "2026-12-16"],
      }),
      sj("weekly", { paused: true, pauseNote: "holiday freeze" }),
    ];

    it("is the default view, over 14 days from the date", async () => {
      const b = backend({ scheduledJobs: jobs() });
      open(b, "/schedules?date=2026-12-15");
      expect(await screen.findByRole("heading", { name: "Dec 15 – Dec 28, 2026" })).toBeInTheDocument();
      expect(screen.getByRole("radio", { name: "Timeline" })).toBeChecked();
      const table = await screen.findByRole("table", { name: "Timeline" });
      expect(within(table).getAllByRole("columnheader")).toHaveLength(15);
      await waitFor(() => expect(windowCalls(b, local(2026, 12, 15))).toHaveLength(1));
      expect(timestampDate(windowCalls(b, local(2026, 12, 15))[0].to!)).toEqual(local(2026, 12, 29));
    });

    it("shows one row per job with its rule, calendar and runs", async () => {
      open(backend({ scheduledJobs: jobs() }), "/schedules?date=2026-12-15");
      const table = await screen.findByRole("table", { name: "Timeline" });
      const row = within(table).getByRole("row", { name: /catalogue/ });
      expect(within(row).getByRole("link", { name: "catalogue" })).toHaveAttribute("href", "/jobs/catalogue");
      expect(within(row).getByText("Every day at 05:00, business days only")).toBeInTheDocument();
      expect(within(row).getByText("br")).toBeInTheDocument();

      // One dot per run; hovering lists the times.
      const d16 = within(row).getByRole("cell", { name: /^Wed, Dec 16, 2026/ });
      expect(d16.querySelectorAll("[data-dot]")).toHaveLength(3);
      expect(d16).toHaveAttribute("title", expect.stringContaining("05:00, 16:00, 20:00"));
      expect(within(row).getByRole("cell", { name: /^Tue, Dec 15, 2026/ }).querySelectorAll("[data-dot]")).toHaveLength(1);

      // A holiday of the job's calendar is marked and named; weekends are marked.
      const xmas = within(row).getByRole("cell", { name: /^Fri, Dec 25, 2026/ });
      expect(xmas).toHaveAttribute("data-holiday", "true");
      expect(xmas).toHaveAttribute("title", expect.stringContaining("Christmas"));
      expect(within(row).getByRole("cell", { name: /^Sat, Dec 19, 2026/ })).toHaveAttribute("data-weekend", "true");
      expect(within(row).getByRole("cell", { name: /^Fri, Dec 18, 2026/ })).not.toHaveAttribute("data-weekend");
    });

    it("counts a busy day past 4 runs", async () => {
      open(backend({ scheduledJobs: jobs() }), "/schedules?date=2026-12-15");
      const row = within(await screen.findByRole("table", { name: "Timeline" })).getByRole("row", { name: /busy/ });
      const cell = within(row).getByRole("cell", { name: /^Thu, Dec 17, 2026/ });
      expect(within(cell).getByText("×6")).toBeInTheDocument();
      expect(cell.querySelectorAll("[data-dot]").length).toBeLessThanOrEqual(1);
      expect(cell).toHaveAttribute("title", expect.stringContaining("08:00, 09:00, 10:00, 11:00, 12:00, 13:00"));
    });

    it("shows a dense schedule as every N min on its run dates", async () => {
      open(backend({ scheduledJobs: jobs() }), "/schedules?date=2026-12-15");
      const row = within(await screen.findByRole("table", { name: "Timeline" })).getByRole("row", { name: /digest/ });
      expect(within(within(row).getByRole("cell", { name: /^Tue, Dec 15, 2026/ })).getByText("every 1 min")).toBeInTheDocument();
      expect(within(within(row).getByRole("cell", { name: /^Thu, Dec 17, 2026/ })).queryByText("every 1 min")).not.toBeInTheDocument();
    });

    it("dims a paused job and says so", async () => {
      open(backend({ scheduledJobs: jobs() }), "/schedules?date=2026-12-15");
      const row = within(await screen.findByRole("table", { name: "Timeline" })).getByRole("row", { name: /weekly/ });
      expect(row).toHaveAttribute("data-paused", "true");
      expect(within(row).getByText("Paused")).toBeInTheDocument();
    });

    it("highlights today's column", async () => {
      open(backend({ scheduledJobs: jobs() }), "/schedules");
      const table = await screen.findByRole("table", { name: "Timeline" });
      const headers = within(table).getAllByRole("columnheader");
      const today = headers.filter((h) => h.getAttribute("aria-current") === "date");
      expect(today).toHaveLength(1);
      expect(headers.indexOf(today[0])).toBe(1);
      expect(today[0]).toHaveAttribute("data-day", localDayKey(new Date()));
    });

    it("moves by 14 days", async () => {
      const b = backend();
      open(b, "/schedules?date=2026-12-15");
      await screen.findByRole("heading", { name: "Dec 15 – Dec 28, 2026" });
      await userEvent.click(screen.getByRole("button", { name: "Next 2 weeks" }));
      expect(await screen.findByRole("heading", { name: "Dec 29, 2026 – Jan 11, 2027" })).toBeInTheDocument();
      expect(screen.getByTestId("url")).toHaveTextContent("date=2026-12-29");
      await waitFor(() => expect(windowCalls(b, local(2026, 12, 29))).toHaveLength(1));
      await userEvent.click(screen.getByRole("button", { name: "Previous 2 weeks" }));
      expect(await screen.findByRole("heading", { name: "Dec 15 – Dec 28, 2026" })).toBeInTheDocument();
    });

    it("says when there are no schedules", async () => {
      open(backend(), "/schedules?date=2026-12-15");
      expect(await screen.findAllByText("No schedules yet.")).not.toHaveLength(0);
    });
  });

  it("month view shows coloured runs on their days and marks holidays", async () => {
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
    expect(link.parentElement).toHaveAttribute("data-hue", jobHue("nightly"));
    const xmas = await day("Fri, Dec 25, 2026");
    expect(within(xmas).getByText("br: Christmas")).toBeInTheDocument();
    expect(xmas).toHaveAttribute("title", expect.stringContaining("br: Christmas"));
    expect(xmas).toHaveAttribute("data-holiday", "true");
    expect(d10).not.toHaveAttribute("data-holiday");
    // Days of the neighbouring months are dimmed and empty.
    expect(await day("Mon, Nov 30, 2026")).toHaveAttribute("data-outside", "true");
  });

  it("month view shows 3 runs a day, and +N more expands a busy day", async () => {
    const times = [8, 9, 10, 11, 12, 13].map((h) => local(2026, 12, 10, h));
    open(backend({ scheduledJobs: [sj("busy", { times })] }));
    const d = await day("Thu, Dec 10, 2026");
    expect(await within(d).findAllByRole("link")).toHaveLength(3);
    await userEvent.click(within(d).getByRole("button", { name: "+3 more" }));
    expect(within(d).getAllByRole("link")).toHaveLength(6);
    expect(within(d).queryByRole("button", { name: "+3 more" })).not.toBeInTheDocument();
  });

  it("next and previous move the month and the URL", async () => {
    const b = backend();
    open(b);
    await screen.findByRole("heading", { name: "December 2026" });
    await waitFor(() => expect(windowCalls(b, local(2026, 12, 1))).toHaveLength(1));
    await userEvent.click(screen.getByRole("button", { name: "Next month" }));
    await screen.findByRole("heading", { name: "January 2027" });
    expect(screen.getByTestId("url")).toHaveTextContent("date=2027-01-01");
    await waitFor(() => expect(windowCalls(b, local(2027, 1, 1))).toHaveLength(1));
    expect(timestampDate(windowCalls(b, local(2027, 1, 1))[0].to!)).toEqual(local(2027, 2, 1));
    await userEvent.click(screen.getByRole("button", { name: "Previous month" }));
    await screen.findByRole("heading", { name: "December 2026" });
    await userEvent.click(screen.getByRole("button", { name: "Today" }));
    expect(screen.getByTestId("url")).not.toHaveTextContent("date=");
  });

  it("week view is a time grid of 7 days", async () => {
    open(
      backend({
        scheduledJobs: [
          sj("nightly", { times: [local(2026, 12, 3, 10)] }),
          sj("digest", { truncated: true, times: [local(2026, 12, 3, 0, 0), local(2026, 12, 3, 0, 1)], dates: ["2026-12-03"] }),
        ],
      }),
      "/schedules?view=month&date=2026-12-03",
    );
    await userEvent.click(await screen.findByRole("radio", { name: "Week" }));
    expect(await screen.findByRole("heading", { name: "Nov 30 – Dec 6, 2026" })).toBeInTheDocument();
    expect(screen.getByTestId("url")).toHaveTextContent("view=week");
    expect(await screen.findAllByRole("group", { name: /, 2026$/ })).toHaveLength(7);
    const d3 = await day("Thu, Dec 3, 2026");
    const link = await within(d3).findByRole("link", { name: "10:00 nightly" });
    // Placed at its time of day: 10:00 is 10/24 of the way down.
    expect(parseFloat((link.parentElement as HTMLElement).style.top)).toBeCloseTo((10 / 24) * 100, 3);
    expect(within(d3).getByText("every 1 min")).toBeInTheDocument();
    expect(within(await day("Fri, Dec 4, 2026")).queryByText("every 1 min")).not.toBeInTheDocument();
  });

  it("opening /schedules?view=week&date=2026-12-03 restores the view", async () => {
    const b = backend();
    open(b, "/schedules?view=week&date=2026-12-03");
    expect(await screen.findByRole("heading", { name: "Nov 30 – Dec 6, 2026" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Week" })).toBeChecked();
    await waitFor(() => expect(windowCalls(b, local(2026, 11, 30))).toHaveLength(1));
    expect(timestampDate(windowCalls(b, local(2026, 11, 30))[0].to!)).toEqual(local(2026, 12, 7));
  });

  describe("schedule cards", () => {
    it("show the rule, calendar, state, coverage warning and next 3 runs", async () => {
      const soon = Date.now() + 3_600_000;
      const times = [0, 1, 2, 3].map((d) => new Date(soon + d * 86_400_000));
      open(
        backend({
          scheduledJobs: [
            sj("nightly", { calendar: "br", times, next: times[0], warning: "calendar br runs out" }),
            sj("weekly", { paused: true, pauseNote: "holiday freeze" }),
          ],
        }),
      );
      const section = (await screen.findByRole("heading", { name: "All schedules" })).closest("section") as HTMLElement;
      const nightly = await within(section).findByRole("article", { name: "nightly" });
      expect(within(nightly).getByRole("link", { name: "nightly" })).toHaveAttribute("href", "/jobs/nightly");
      expect(within(nightly).getByText("Rule of nightly")).toBeInTheDocument();
      expect(within(nightly).getByText("br")).toBeInTheDocument();
      expect(within(nightly).getByText("Active")).toBeInTheDocument();
      expect(within(nightly).getByTitle("calendar br runs out")).toBeInTheDocument();
      expect(within(nightly).getByText("calendar br runs out")).toBeInTheDocument();
      expect(within(within(nightly).getByRole("list", { name: "Next runs" })).getAllByRole("listitem")).toHaveLength(3);
      // The rule is in the job's zone; the next runs are in the viewer's.
      expect(within(nightly).getByText("your time")).toBeInTheDocument();
      expect(within(nightly).getByText(/^in /)).toBeInTheDocument();
      const weekly = within(section).getByRole("article", { name: "weekly" });
      expect(within(weekly).getByText("Paused")).toBeInTheDocument();
      expect(within(weekly).getByText("holiday freeze")).toBeInTheDocument();
      expect(within(weekly).queryByRole("list", { name: "Next runs" })).not.toBeInTheDocument();
    });

    it("show the schedule's next run, not the first time of the viewed month", async () => {
      const next = new Date(Date.now() + 3 * 86_400_000 + 3_600_000);
      open(backend({ scheduledJobs: [sj("nightly", { times: [local(2027, 2, 10, 10)], next })] }), "/schedules?view=month&date=2027-02-15");
      expect(within(await card("nightly")).getByText(/^in 3d/)).toBeInTheDocument();
    });

    it("keep a long pause note out of the header, so the name keeps its room", async () => {
      const note = "frozen until the quarter-end audit finishes ".repeat(4).trim();
      open(backend({ scheduledJobs: [sj("weekly", { paused: true, pauseNote: note })] }));
      const c = await card("weekly");
      const badge = within(c).getByText("Paused");
      expect(badge).not.toHaveTextContent("audit");
      const shown = within(c).getByText(note);
      expect(shown).toHaveAttribute("title", note);
      expect(badge.closest("[data-card-header]")).not.toContainElement(shown);
    });

    it("show no next run without one", async () => {
      open(backend({ scheduledJobs: [sj("nightly")] }), "/schedules?view=month&date=2027-02-15");
      const c = await card("nightly");
      expect(within(c).queryByText(/^in /)).not.toBeInTheDocument();
      expect(within(c).getByText("No upcoming runs")).toBeInTheDocument();
    });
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
