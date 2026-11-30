import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { BusinessDaySchema } from "../../gen/ajs/v1/jobspec_pb";
import { JobScheduleSchema, type JobSchedule } from "../../gen/ajs/v1/schedule_pb";
import { renderApp } from "../../test/render";
import { ScheduleSection } from "./ScheduleSection";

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

function section() {
  return screen.getByRole("heading", { name: "Schedule" }).closest("section")!;
}

describe("ScheduleSection", () => {
  it("shows the rule, the next runs in the schedule's zone and the coverage warning", () => {
    renderApp(
      <ScheduleSection
        schedule={schedule({
          coverageWarning: "calendar br has holidays only through 2026-12-31; runs after that ignore holidays",
        })}
      />,
    );
    expect(within(section()).getByText("1st business day of the month at 10:00, America/Sao_Paulo, calendar br")).toBeInTheDocument();
    expect(within(section()).getByText("Tue, Dec 1, 2026, 10:00")).toBeInTheDocument();
    expect(within(section()).getByText("Mon, Jan 4, 2027, 10:00")).toBeInTheDocument();
    expect(within(section()).getByRole("alert")).toHaveTextContent("calendar br has holidays only through 2026-12-31");
  });

  it("shows next runs in the schedule's zone, not the browser's", () => {
    renderApp(<ScheduleSection schedule={schedule({ timezone: "Europe/Lisbon", description: "x" })} />);
    expect(within(section()).getByText("Tue, Dec 1, 2026, 13:00")).toBeInTheDocument();
  });

  it("says when the next runs are unavailable", () => {
    renderApp(<ScheduleSection schedule={schedule({ nextRunTimes: [], nextRunTimesUnavailable: true })} />);
    expect(within(section()).getByText(/Next runs unavailable/)).toBeInTheDocument();
  });
});
