import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { BusinessDaySchema } from "./gen/ajs/v1/jobspec_pb";
import { JobScheduleSchema, type JobSchedule } from "./gen/ajs/v1/schedule_pb";
import { backend, renderApp } from "./test/backend";

function schedule(over: Partial<Omit<JobSchedule, "$typeName" | "$unknown">> = {}): JobSchedule {
  return create(JobScheduleSchema, {
    jobName: "digest",
    jobVersion: 2,
    timezone: "America/Sao_Paulo",
    calendar: "br",
    businessDay: create(BusinessDaySchema, { n: 1, at: "10:00" }),
    description: "1st business day of the month at 10:00, America/Sao_Paulo, calendar br",
    nextRunTimes: [timestampFromMs(Date.UTC(2026, 11, 1, 13)), timestampFromMs(Date.UTC(2027, 0, 4, 13))],
    ...over,
  });
}

describe("job schedule", () => {
  it("shows the rule, the next runs in the schedule's zone and the coverage warning", async () => {
    renderApp(
      backend({
        schedules: {
          digest: schedule({
            coverageWarning: "calendar br has holidays only through 2026-12-31; runs after that ignore holidays",
          }),
        },
      }),
      "/jobs/digest",
    );
    const section = (await screen.findByRole("heading", { name: "Schedule" })).closest("section")!;
    expect(await within(section).findByText("1st business day of the month at 10:00, America/Sao_Paulo, calendar br")).toBeInTheDocument();
    expect(within(section).getByText("Tue, Dec 1, 2026, 10:00")).toBeInTheDocument();
    expect(within(section).getByText("Mon, Jan 4, 2027, 10:00")).toBeInTheDocument();
    expect(within(section).getByRole("alert")).toHaveTextContent("calendar br has holidays only through 2026-12-31");
  });

  it("shows next runs in the schedule's zone, not the browser's", async () => {
    renderApp(backend({ schedules: { digest: schedule({ timezone: "Europe/Lisbon", description: "x" }) } }), "/jobs/digest");
    const section = (await screen.findByRole("heading", { name: "Schedule" })).closest("section")!;
    expect(await within(section).findByText("Tue, Dec 1, 2026, 13:00")).toBeInTheDocument();
  });

  it("says when the next runs are unavailable", async () => {
    renderApp(backend({ schedules: { digest: schedule({ nextRunTimes: [], nextRunTimesUnavailable: true }) } }), "/jobs/digest");
    const section = (await screen.findByRole("heading", { name: "Schedule" })).closest("section")!;
    expect(await within(section).findByText(/Next runs unavailable/)).toBeInTheDocument();
  });

  it("shows manual and no schedule section for a job without a schedule", async () => {
    renderApp(backend(), "/jobs/digest");
    expect(await screen.findByText("manual")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Schedule" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
