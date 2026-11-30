import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { daysUntil, formatCivilDate } from "./civilDate";
import { Weekday } from "./gen/ajs/v1/calendar_pb";
import { backend, calendar, renderApp } from "./test/backend";

afterEach(() => {
  vi.useRealTimers();
});

// today pins the clock (timers still run, so the app's fetches resolve).
function today(iso: string) {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ["Date"] });
  vi.setSystemTime(new Date(`${iso}T12:00:00`));
}

describe("civil dates", () => {
  it("formats a date as the day it names, whatever the browser's time zone", () => {
    expect(new Date().getTimezoneOffset()).toBeGreaterThan(0); // the tests run west of UTC
    expect(formatCivilDate("2026-12-25")).toBe("Fri, Dec 25, 2026");
    expect(formatCivilDate("2027-01-01")).toBe("Fri, Jan 1, 2027");
  });

  it("counts days to a date from a local day", () => {
    expect(daysUntil("2026-12-31", new Date(2026, 11, 1, 23, 30))).toBe(30);
    expect(daysUntil("2026-12-01", new Date(2026, 11, 1, 0, 5))).toBe(0);
    expect(daysUntil("2026-11-30", new Date(2026, 11, 1, 9))).toBe(-1);
  });
});

describe("calendars pages", () => {
  it("lists calendars as cards with their weekend and coverage", async () => {
    today("2026-06-01");
    renderApp(backend({ calendars: [calendar("br"), calendar("gulf", { weekendDays: [Weekday.FRIDAY, Weekday.SATURDAY], holidaysThrough: "" })] }), "/calendars");
    const br = await screen.findByRole("article", { name: "br" });
    expect(br).toHaveTextContent("Sat");
    expect(br).toHaveTextContent("Sun");
    expect(br).toHaveTextContent("Holidays through 2026-12-31");
    const gulf = screen.getByRole("article", { name: "gulf" });
    expect(gulf).toHaveTextContent("Fri");
    expect(gulf).toHaveTextContent("No holidays entered");
  });

  it("shows a calendar's holidays on the day they fall", async () => {
    today("2026-06-01");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars/br");
    const table = await screen.findByRole("table", { name: "Holidays in 2026" });
    expect(within(table).getByText("Fri, Dec 25, 2026")).toBeInTheDocument();
    expect(within(table).getByText("Synthetic Winter Day")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("warns when the holiday list ends within 60 days", async () => {
    today("2026-12-01");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars/br");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Holidays are entered only through Thu, Dec 31, 2026. Runs after that ignore holidays.",
    );
  });

  it("does not warn when the list runs 90 days ahead", async () => {
    today("2026-10-02");
    renderApp(backend({ calendars: [calendar("br")] }), "/calendars/br");
    await screen.findByRole("table", { name: "Holidays in 2026" });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("warns when no holidays were entered", async () => {
    today("2026-06-01");
    renderApp(backend({ calendars: [calendar("gulf", { holidaysThrough: "", holidays: [] })] }), "/calendars/gulf");
    expect(await screen.findByRole("alert")).toHaveTextContent("No holidays have been entered.");
  });

  it("says when a calendar does not exist", async () => {
    renderApp(backend(), "/calendars/missing");
    expect(await screen.findByText(/calendar not found/)).toBeInTheDocument();
  });
});
