import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { JobScheduleSchema, type JobSchedule } from "../../gen/ajs/v1/schedule_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, renderPage } from "../../test/backend";
import { ScheduleTab } from "./ScheduleTab";

function schedule(over: Partial<Omit<JobSchedule, "$typeName" | "$unknown">> = {}): JobSchedule {
  return create(JobScheduleSchema, {
    jobName: "digest",
    jobVersion: 2,
    timezone: "America/Sao_Paulo",
    description: "Every day at 06:00, America/Sao_Paulo",
    nextRunTimes: Array.from({ length: 20 }, (_, i) => timestampFromMs(Date.UTC(2026, 11, 1 + i, 9))),
    ...over,
  });
}

function show(b: ReturnType<typeof backend>) {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/schedule" element={<ScheduleTab />} />
    </Routes>,
    "/jobs/digest/schedule",
  );
}

describe("ScheduleTab", () => {
  it("lists the 20 next times in the schedule's zone with UTC on hover", async () => {
    show(backend({ schedules: { digest: schedule() } }));
    await screen.findByText("Every day at 06:00, America/Sao_Paulo");
    const items = screen.getAllByRole("listitem");
    expect(items).toHaveLength(20);
    expect(items[0]).toHaveAttribute("title", "2026-12-01 09:00 UTC");
  });

  it("pauses with a note, then reloads the schedule", async () => {
    const b = backend({ schedules: { digest: schedule() } });
    b.pauseSchedule.mockImplementation((_job, note) => {
      b.schedules.digest = schedule({ paused: true, pauseNote: note });
    });
    show(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Pause" }));
    await user.type(screen.getByLabelText("Note (optional)"), "maintenance");
    await user.click(screen.getByRole("button", { name: "Pause schedule" }));
    await waitFor(() => expect(b.pauseSchedule).toHaveBeenCalledWith("digest", "maintenance"));
    expect(await screen.findByText("Paused: maintenance")).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Resume" }));
    await waitFor(() => expect(b.resumeSchedule).toHaveBeenCalledWith("digest"));
  });

  it("counts the note in bytes and blocks a note over 1000 bytes", async () => {
    const b = backend({ schedules: { digest: schedule() } });
    show(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Pause" }));
    await user.click(screen.getByLabelText("Note (optional)"));
    await user.paste("é".repeat(600));
    expect(screen.getByText("1200 of 1000 bytes")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Pause schedule" })).toBeDisabled();
    expect(b.pauseSchedule).not.toHaveBeenCalled();
  });

  it("refuses to submit a note over 1000 bytes even when the form is submitted directly", async () => {
    const b = backend({ schedules: { digest: schedule() } });
    show(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Pause" }));
    await user.click(screen.getByLabelText("Note (optional)"));
    await user.paste("é".repeat(600));
    fireEvent.submit(screen.getByLabelText("Note (optional)").closest("form")!);
    await new Promise((r) => setTimeout(r, 50));
    expect(b.pauseSchedule).not.toHaveBeenCalled();
  });

  it("disables Pause and Resume without the run scope", async () => {
    show(backend({ scopes: [Scope.READ], schedules: { digest: schedule() } }));
    const pause = await screen.findByRole("button", { name: "Pause" });
    expect(pause).toBeDisabled();
    expect(pause).toHaveAttribute("title", "Needs a token with the run scope");
    expect(screen.getByText("Needs a token with the run scope")).toBeInTheDocument();
  });

  it("shows an error when pausing fails", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    const b = backend({
      schedules: { digest: schedule() },
      scheduleError: new ConnectError("no way", Code.Internal),
    });
    show(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Pause" }));
    await user.click(screen.getByRole("button", { name: "Pause schedule" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("no way");
  });

  it("links to the calendar and shows the coverage warning", async () => {
    show(
      backend({
        schedules: {
          digest: schedule({
            calendar: "br",
            coverageWarning: "calendar br ends in 2027",
          }),
        },
      }),
    );
    const link = await screen.findByRole("link", { name: "br" });
    expect(link).toHaveAttribute("href", "/calendars/br");
    expect(screen.getByRole("alert")).toHaveTextContent("calendar br ends in 2027");
  });

  it("says so when the job has no schedule", async () => {
    show(backend());
    expect(await screen.findByText("This job has no schedule. Add one in the job's spec.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
  });
});
