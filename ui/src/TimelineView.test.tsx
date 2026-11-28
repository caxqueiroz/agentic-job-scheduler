import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { approval, eventWait, t0, taskRun } from "./test/backend";
import { TimelineView } from "./TimelineView";

describe("TimelineView", () => {
  it("says what a waiting task waits for", () => {
    render(
      <MemoryRouter>
        <TimelineView
          taskRuns={[taskRun("close", 1, TaskRunStatus.WAITING, 0), taskRun("review", 1, TaskRunStatus.WAITING, 0), taskRun("plain", 1, TaskRunStatus.WAITING, 0)]}
          nowMs={t0 + 60_000}
          linkFor={(id) => `/t/${id}`}
          eventWaits={[eventWait("close")]}
          approvals={[approval("review")]}
        />
      </MemoryRouter>,
    );
    expect(screen.getByLabelText(/^close attempt 1: waiting for event,/)).toBeInTheDocument();
    expect(screen.getByLabelText(/^review attempt 1: waiting for approval,/)).toBeInTheDocument();
    expect(screen.getByLabelText(/^plain attempt 1: waiting,/)).toBeInTheDocument();
  });
});
