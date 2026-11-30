import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ListRunsResponseSchema, RunSchema, RunStatus } from "../../gen/ajs/v1/run_pb";
import { graphPollMs } from "./graphPoll";

const res = (...s: RunStatus[]) =>
  create(ListRunsResponseSchema, { runs: s.map((status) => create(RunSchema, { status })) });

describe("graphPollMs", () => {
  it("polls every 5 s while a run is not finished", () => {
    expect(graphPollMs(res(RunStatus.SUCCEEDED, RunStatus.RUNNING))).toBe(5000);
  });
  it("polls every 30 s when every run has finished, or there is no data", () => {
    expect(graphPollMs(res(RunStatus.SUCCEEDED, RunStatus.FAILED))).toBe(30_000);
    expect(graphPollMs(undefined)).toBe(30_000);
  });
});
