import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, describe, expect, it, vi } from "vitest";

import { HolidaySchema, Weekday } from "../gen/ajs/v1/calendar_pb";
import { ScheduledJobSchema } from "../gen/ajs/v1/insights_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { colorModeKey } from "../colorMode";
import { backend, calendar, renderApp, type Backend, type CalendarWrite } from "../test/backend";
import { rgb, rootToken } from "../test/style";

afterEach(() => {
  vi.useRealTimers();
});

function today(iso: string) {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ["Date"] });
  vi.setSystemTime(new Date(`${iso}T12:00:00`));
}

const admin = [Scope.READ, Scope.ADMIN];

function usedBy(job: string, cal: string, over: { warning?: string; description?: string; next?: number } = {}) {
  return create(ScheduledJobSchema, {
    schedule: create(JobScheduleSchema, {
      jobName: job,
      calendar: cal,
      timezone: "UTC",
      description: over.description ?? `Every business day at 09:00 (${job})`,
      coverageWarning: over.warning ?? "",
      nextRunTimes: over.next ? [timestampFromMs(over.next)] : [],
    }),
  });
}

function writes(b: Backend, op: CalendarWrite["op"]) {
  return (b.calendarWrites ?? []).filter((w) => w.op === op);
}

describe("calendar cards", () => {
  it("shows the coverage pill in green, amber and red", async () => {
    today("2026-12-01");
    const b = backend({
      calendars: [calendar("far", { holidaysThrough: "2027-12-31" }), calendar("soon"), calendar("none", { holidaysThrough: "", holidays: [] })],
    });
    renderApp(b, "/calendars");
    const pill = async (n: string) => within(await screen.findByRole("article", { name: n })).getByTestId("coverage");
    expect(await pill("far")).toHaveTextContent("Holidays through 2027-12-31");
    expect(await pill("far")).toHaveAttribute("data-tone", "green");
    expect(await pill("soon")).toHaveTextContent("Ends in 30 days");
    expect(await pill("soon")).toHaveAttribute("data-tone", "amber");
    expect(await pill("none")).toHaveTextContent("No holidays entered");
    expect(await pill("none")).toHaveAttribute("data-tone", "red");
  });

  it("links the whole card and shows a micro heatmap, the year's stats and the jobs that use it", async () => {
    today("2026-12-01");
    const b = backend({
      calendars: [calendar("br")],
      scheduledJobs: [usedBy("digest", "br"), usedBy("report", "br"), usedBy("other", "gulf"), usedBy("plain", "")],
    });
    renderApp(b, "/calendars");
    const card = await screen.findByRole("article", { name: "br" });
    expect(within(card).getByRole("link", { name: "br" })).toHaveAttribute("href", "/calendars/br");
    const map = await within(card).findByRole("img", { name: /^Year 2026/ });
    expect(map.querySelector('[data-date="2026-12-25"]')).toHaveAttribute("data-kind", "holiday");
    expect(map.querySelector('[data-date="2026-12-05"]')).toHaveAttribute("data-kind", "weekend");
    expect(map.querySelector('[data-date="2026-12-01"]')).toHaveAttribute("data-today", "true");
    expect(within(card).getByTestId("stats")).toHaveTextContent(
      "259 business days in 2026 · 2 holidays · Next: Synthetic Winter Day, in 24 days",
    );
    const used = within(card).getByRole("group", { name: "Used by" });
    expect(await within(used).findByRole("link", { name: "digest" })).toHaveAttribute("href", "/jobs/digest");
    expect(within(used).getByRole("link", { name: "report" })).toBeInTheDocument();
    expect(within(card).queryByRole("link", { name: "other" })).not.toBeInTheDocument();
  });

  it("says when no holiday is ahead and no job uses the calendar", async () => {
    today("2026-12-26");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars");
    const card = await screen.findByRole("article", { name: "br" });
    await waitFor(() => expect(within(card).getByTestId("stats")).toHaveTextContent("259 business days in 2026 · 2 holidays · No holiday ahead"));
    expect(await within(card).findByText("No job uses it yet")).toBeInTheDocument();
  });

  it("asks for a 31-day window of schedules", async () => {
    today("2026-12-01");
    const b = backend({ calendars: [calendar("br")] });
    renderApp(b, "/calendars");
    await screen.findByRole("article", { name: "br" });
    await waitFor(() => expect(b.listSchedules).toHaveBeenCalled());
    const req = b.listSchedules.mock.calls[0][0];
    const days = (Number(req.to!.seconds) - Number(req.from!.seconds)) / 86400;
    expect(days).toBe(31);
  });

  it("has crumbs and an empty state with the create button for admins", async () => {
    renderApp(backend({ scopes: admin }), "/calendars");
    expect(await screen.findByText(/No calendars yet/)).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "+ New calendar" }).length).toBeGreaterThanOrEqual(2);
  });

  it("hides the create button from read-only tokens", async () => {
    renderApp(backend({ scopes: [Scope.READ], calendars: [calendar("br")] }), "/calendars");
    await screen.findByRole("article", { name: "br" });
    expect(screen.queryByRole("button", { name: "+ New calendar" })).not.toBeInTheDocument();
  });

  it("creates a calendar with a name and weekend days, Saturday and Sunday by default", async () => {
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br")] });
    renderApp(b, "/calendars");
    await screen.findByRole("article", { name: "br" });
    await user.click(screen.getByRole("button", { name: "+ New calendar" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("checkbox", { name: "Saturday" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Sunday" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Friday" })).not.toBeChecked();
    await user.type(within(dialog).getByLabelText("Name"), "Bad Name");
    await user.click(within(dialog).getByRole("button", { name: "Create" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(/lower-case letters, digits and hyphens/);
    expect(writes(b, "create")).toHaveLength(0);
    await user.clear(within(dialog).getByLabelText("Name"));
    await user.type(within(dialog).getByLabelText("Name"), "gulf");
    await user.click(within(dialog).getByRole("checkbox", { name: "Sunday" }));
    await user.click(within(dialog).getByRole("checkbox", { name: "Friday" }));
    await user.click(within(dialog).getByRole("button", { name: "Create" }));
    await waitFor(() => expect(writes(b, "create")).toHaveLength(1));
    expect(writes(b, "create")[0].req).toMatchObject({ name: "gulf", weekendDays: [Weekday.FRIDAY, Weekday.SATURDAY] });
    expect(await screen.findByRole("article", { name: "gulf" })).toBeInTheDocument();
  });
});

describe("calendar page", () => {
  it("draws a year heatmap: weekends grey, holidays with their name, today ringed", async () => {
    today("2026-12-10");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars/br");
    await screen.findByRole("table", { name: "Holidays in 2026" });
    const map = screen.getByRole("img", { name: /^Year 2026/ });
    const cell = (d: string) => map.querySelector(`[data-date="${d}"]`)!;
    expect(cell("2026-12-25")).toHaveAttribute("data-kind", "holiday");
    expect(cell("2026-12-25").querySelector("title")).toHaveTextContent("Fri, Dec 25, 2026 · Synthetic Winter Day");
    expect(cell("2026-12-05")).toHaveAttribute("data-kind", "weekend"); // a Saturday
    expect(cell("2026-12-07")).toHaveAttribute("data-kind", "business");
    expect(cell("2026-12-10")).toHaveAttribute("data-today", "true");
    expect(cell("2026-12-11")).not.toHaveAttribute("data-today");
    expect(map.querySelectorAll("[data-date]")).toHaveLength(365);
    expect(map.querySelectorAll("[data-month]")).toHaveLength(12);
    expect(map).toHaveTextContent("Mon");
    expect(map).toHaveTextContent("Wed");
    expect(map).toHaveTextContent("Fri");
    const legend = screen.getByRole("list", { name: "Legend" });
    expect(legend).toHaveTextContent("Business day");
    expect(legend).toHaveTextContent("Weekend");
    expect(legend).toHaveTextContent("Holiday");
    expect(legend).toHaveTextContent("Today");
  });

  it("lists upcoming holidays across the year's end with a date badge and the days to go", async () => {
    today("2026-12-01");
    const holidays = [
      create(HolidaySchema, { date: "2026-01-01", name: "Synthetic New Year" }),
      create(HolidaySchema, { date: "2026-12-25", name: "Synthetic Winter Day" }),
      create(HolidaySchema, { date: "2027-01-01", name: "Synthetic New Year 2027" }),
    ];
    renderApp(backend({ calendars: [calendar("br", { holidays, holidaysThrough: "2027-12-31" })] }), "/calendars/br");
    const list = await screen.findByRole("list", { name: "Upcoming holidays" });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent("Dec25");
    expect(items[0]).toHaveTextContent("Synthetic Winter Day");
    expect(items[0]).toHaveTextContent("Friday");
    expect(items[0]).toHaveTextContent("in 24 days");
    expect(items[1]).toHaveTextContent("Jan1");
    expect(items[1]).toHaveTextContent("Synthetic New Year 2027");
    expect(items[1]).toHaveTextContent("in 31 days");
  });

  it("says when no holiday is ahead", async () => {
    today("2026-12-01");
    renderApp(backend({ calendars: [calendar("br", { holidays: [], holidaysThrough: "" })] }), "/calendars/br");
    expect(await screen.findByText("No upcoming holidays entered.")).toBeInTheDocument();
  });

  it("has crumbs, the coverage pill and the year's numbers in the header card", async () => {
    today("2026-12-01");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars/br");
    const header = await screen.findByRole("region", { name: "Calendar br" });
    expect(within(header).getByTestId("coverage")).toHaveTextContent("Ends in 30 days");
    expect(within(header).getByRole("group", { name: "Business days in 2026" })).toHaveTextContent("259");
    expect(within(header).getByRole("group", { name: "Holidays in 2026" })).toHaveTextContent("2");
    expect(within(header).getByRole("group", { name: "Weekend" })).toHaveTextContent("Sat, Sun");
    expect(within(header).getByRole("group", { name: "Holidays entered through" })).toHaveTextContent("Thu, Dec 31, 2026");
  });

  it("keeps an h1 with the calendar's name when it cannot be read", async () => {
    renderApp(backend({ calendars: [] }), "/calendars/missing");
    expect(await screen.findByRole("heading", { level: 1, name: "missing" })).toBeInTheDocument();
    expect(await screen.findByText(/calendar not found/)).toBeInTheDocument();
  });

  it("opens the holiday editor in the Holidays tab", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    renderApp(backend({ scopes: admin, calendars: [calendar("br")] }), "/calendars/br");
    await user.click(await screen.findByRole("tab", { name: "Jobs" }));
    await user.click(screen.getByRole("button", { name: "Edit holidays" }));
    const panel = await screen.findByRole("tabpanel", { name: "Holidays" });
    expect(within(panel).getByRole("region", { name: "Edit holidays" })).toBeInTheDocument();
  });

  it("keeps an open draft when Edit holidays is clicked from another tab", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    renderApp(backend({ scopes: admin, calendars: [calendar("br")] }), "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    const name = within(editor).getByLabelText("Name of row 1");
    await user.clear(name);
    await user.type(name, "Synthetic Draft Day");
    await user.click(screen.getByRole("tab", { name: "Jobs" }));
    await user.click(screen.getByRole("button", { name: "Edit holidays" }));
    const again = await screen.findByRole("region", { name: "Edit holidays" });
    expect(within(again).getByDisplayValue("Synthetic Draft Day")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit holidays" }));
    await waitFor(() => expect(screen.queryByRole("region", { name: "Edit holidays" })).not.toBeInTheDocument());
  });

  it("locks the year while the holiday editor is open, so a draft is never dropped", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    renderApp(backend({ scopes: admin, calendars: [calendar("br")] }), "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    await user.type(within(editor).getByLabelText("Name of row 1"), " draft");
    const reason = "Save or cancel your holiday edits first";
    for (const control of [
      screen.getByRole("button", { name: "Previous year" }),
      screen.getByRole("button", { name: "Next year" }),
      screen.getByLabelText("Year"),
    ]) {
      expect(control).toBeDisabled();
      expect(control).toHaveAttribute("title", reason);
    }
    expect(screen.getByRole("region", { name: "Edit holidays" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit holidays" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Next year" })).toBeEnabled());
    expect(screen.getByLabelText("Year")).toBeEnabled();
    expect(screen.getByRole("button", { name: "Previous year" })).not.toHaveAttribute("title");
  });

  it("changes the year with the selector and the arrows", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const holidays = [
      create(HolidaySchema, { date: "2026-12-25", name: "Synthetic Winter Day" }),
      create(HolidaySchema, { date: "2027-01-01", name: "Synthetic New Year 2027" }),
    ];
    renderApp(backend({ calendars: [calendar("br", { holidays, holidaysThrough: "2027-12-31" })] }), "/calendars/br");
    const t26 = await screen.findByRole("table", { name: "Holidays in 2026" });
    expect(within(t26).queryByText("Synthetic New Year 2027")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next year" }));
    const t27 = await screen.findByRole("table", { name: "Holidays in 2027" });
    expect(within(t27).getByText("Synthetic New Year 2027")).toBeInTheDocument();
    expect(within(t27).getByText("Friday")).toBeInTheDocument();
    expect(screen.getByLabelText("Year")).toHaveValue("2027");
    expect(screen.getByRole("group", { name: "Holidays in 2027" })).toHaveTextContent("1");
    await user.selectOptions(screen.getByLabelText("Year"), "2026");
    expect(await screen.findByRole("table", { name: "Holidays in 2026" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Previous year" }));
    expect(await screen.findByText(/No holidays in 2025/)).toBeInTheDocument();
  });

  it("lists the jobs that use the calendar with their schedule in words", async () => {
    today("2026-12-01");
    const user = userEvent.setup();
    const next = new Date(2026, 11, 2, 9).getTime();
    const b = backend({
      calendars: [calendar("br")],
      scheduledJobs: [usedBy("digest", "br", { description: "Every business day at 09:00", next }), usedBy("other", "gulf")],
    });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("tab", { name: "Jobs" }));
    const table = await screen.findByRole("table", { name: "Jobs using br" });
    expect(within(table).getByRole("link", { name: "digest" })).toHaveAttribute("href", "/jobs/digest");
    expect(within(table).getByText("Every business day at 09:00")).toBeInTheDocument();
    expect(within(table).getByText(/^in /)).toBeInTheDocument();
    expect(within(table).queryByText("other")).not.toBeInTheDocument();
  });

  it("shows where the list ends and the server's coverage warning", async () => {
    today("2026-12-01");
    const user = userEvent.setup();
    const warning = "calendar br has holidays only through 2026-12-31; runs after that ignore holidays";
    renderApp(backend({ calendars: [calendar("br")], scheduledJobs: [usedBy("digest", "br", { warning })] }), "/calendars/br");
    await user.click(await screen.findByRole("tab", { name: "Coverage" }));
    const panel = await screen.findByRole("tabpanel", { name: "Coverage" });
    expect(within(panel).getByText(/ends on 2026-12-31/)).toBeInTheDocument();
    expect(await within(panel).findByText(warning)).toBeInTheDocument();
    expect(within(panel).getByText("Created 2026-01-02 06:00:00")).toHaveAttribute("title", "2026-01-02 09:00 UTC");
  });

  it("writes the scheduler's warnings in the readable warning colour, dark mode included", async () => {
    localStorage.setItem(colorModeKey, "dark");
    const user = userEvent.setup();
    const warning = "calendar br has no holidays entered; runs ignore holidays";
    renderApp(backend({ calendars: [calendar("br")], scheduledJobs: [usedBy("digest", "br", { warning })] }), "/calendars/br");
    await user.click(await screen.findByRole("tab", { name: "Coverage" }));
    const text = await within(await screen.findByRole("tabpanel", { name: "Coverage" })).findByText(warning);
    expect(getComputedStyle(text).color).toBe(rgb(rootToken("--chakra-colors-fg-warning")));
  });

  it("hides every edit control from read-only tokens", async () => {
    renderApp(backend({ scopes: [Scope.READ], calendars: [calendar("br")] }), "/calendars/br");
    await screen.findByRole("table", { name: /Holidays in/ });
    for (const n of ["Edit weekend", "Edit holidays", "Delete"]) {
      expect(screen.queryByRole("button", { name: n })).not.toBeInTheDocument();
    }
    expect(screen.getByText("Only admin tokens can change calendars.")).toBeInTheDocument();
  });

  it("edits the weekend days", async () => {
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br")] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit weekend" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("checkbox", { name: "Friday" }));
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(b, "update")).toHaveLength(1));
    expect(writes(b, "update")[0].req).toMatchObject({ name: "br", weekendDays: [Weekday.FRIDAY, Weekday.SATURDAY, Weekday.SUNDAY] });
  });

  it("adds a holiday row and saves the year with the right range and through date", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br", { holidaysThrough: "2026-12-31" })] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    expect(within(editor).getByLabelText("Date of row 1")).toHaveValue("2026-01-01");
    await user.click(within(editor).getByRole("button", { name: "Add row" }));
    await user.type(within(editor).getByLabelText("Date of row 3"), "2026-09-07");
    await user.type(within(editor).getByLabelText("Name of row 3"), "Synthetic Day");
    await user.click(within(editor).getByRole("button", { name: "Delete row 1" }));
    await user.click(within(editor).getByRole("button", { name: "Save holidays" }));
    await waitFor(() => expect(writes(b, "setHolidays")).toHaveLength(1));
    const { req } = writes(b, "setHolidays")[0];
    expect(req).toMatchObject({ name: "br", from: "2026-01-01", to: "2026-12-31", holidaysThrough: "2026-12-31" });
    expect((req as { holidays: { date: string; name: string }[] }).holidays.map((h) => [h.date, h.name])).toEqual([
      ["2026-09-07", "Synthetic Day"],
      ["2026-12-25", "Synthetic Winter Day"],
    ]);
    await waitFor(() => expect(screen.queryByRole("region", { name: "Edit holidays" })).not.toBeInTheDocument());
  });

  it("keeps a later holidaysThrough than the year's end", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br", { holidaysThrough: "2027-12-31" })] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    await user.click(await screen.findByRole("button", { name: "Save holidays" }));
    await waitFor(() => expect(writes(b, "setHolidays")).toHaveLength(1));
    expect(writes(b, "setHolidays")[0].req).toMatchObject({ holidaysThrough: "2027-12-31" });
  });

  it("rejects a date outside the year", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br")] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    const date = within(editor).getByLabelText("Date of row 1");
    await user.clear(date);
    await user.type(date, "2027-01-01");
    await user.click(within(editor).getByRole("button", { name: "Save holidays" }));
    expect(within(editor).getByRole("alert")).toHaveTextContent(/2026/);
    expect(writes(b, "setHolidays")).toHaveLength(0);
  });

  it("pastes lines and rejects a bad date inline", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br", { holidays: [], holidaysThrough: "" })] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    await user.click(within(editor).getByRole("button", { name: "Paste" }));
    const box = within(editor).getByLabelText("Paste holidays");
    await user.click(box);
    await user.paste("2026-02-30, Not a day\n2026-05-01, Synthetic Labour Day");
    await user.click(within(editor).getByRole("button", { name: "Add pasted lines" }));
    expect(within(editor).getByRole("alert")).toHaveTextContent(/Line 1/);
    expect(within(editor).queryByDisplayValue("Synthetic Labour Day")).not.toBeInTheDocument();
    await user.clear(box);
    await user.click(box);
    await user.paste("2026-01-01, Synthetic New Year's Day\n2026-05-01, Synthetic Labour Day");
    await user.click(within(editor).getByRole("button", { name: "Add pasted lines" }));
    expect(within(editor).getByDisplayValue("Synthetic New Year's Day")).toBeInTheDocument();
    expect(within(editor).getByDisplayValue("Synthetic Labour Day")).toBeInTheDocument();
    await user.click(within(editor).getByRole("button", { name: "Save holidays" }));
    await waitFor(() => expect(writes(b, "setHolidays")).toHaveLength(1));
    expect(writes(b, "setHolidays")[0].req).toMatchObject({ from: "2026-01-01", to: "2026-12-31", holidaysThrough: "2026-12-31" });
  });

  it("shows a server error inline when saving fails", async () => {
    today("2026-06-01");
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br")], calendarError: new ConnectError("too many holidays", Code.InvalidArgument) });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Edit holidays" }));
    const editor = await screen.findByRole("region", { name: "Edit holidays" });
    await user.click(within(editor).getByRole("button", { name: "Save holidays" }));
    expect(await within(editor).findByText(/too many holidays/)).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Edit holidays" })).toBeInTheDocument();
  });

  it("deletes after a confirmation", async () => {
    const user = userEvent.setup();
    const b = backend({ scopes: admin, calendars: [calendar("br")] });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    expect(writes(b, "delete")).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Delete calendar" }));
    await waitFor(() => expect(writes(b, "delete")).toHaveLength(1));
    expect(writes(b, "delete")[0].req).toMatchObject({ name: "br" });
    expect(await screen.findByText(/No calendars yet/)).toBeInTheDocument();
  });

  it("shows the server's refusal when jobs still use the calendar", async () => {
    const user = userEvent.setup();
    const msg = "calendar br is used by job digest";
    const b = backend({ scopes: admin, calendars: [calendar("br")], calendarError: new ConnectError(msg, Code.FailedPrecondition) });
    renderApp(b, "/calendars/br");
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Delete calendar" }));
    expect(await within(dialog).findByText(msg)).toBeInTheDocument();
  });
});
