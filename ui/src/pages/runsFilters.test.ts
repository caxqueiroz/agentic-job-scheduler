import { describe, expect, it } from "vitest";

import { FailureClass, RunStatus } from "../gen/ajs/v1/run_pb";
import { filtersToParams, isFiltered, noFilters, readFilters } from "./runsFilters";

describe("runs filters in the URL", () => {
  const filters = {
    ...noFilters,
    job: "a",
    statuses: [RunStatus.FAILED],
    classes: [FailureClass.TIMEOUT],
    after: "2026-11-01T00:00",
    before: "2026-11-02T00:00",
  };
  const query = "job=a&status=failed&class=timeout&after=2026-11-01T00%3A00&before=2026-11-02T00%3A00";

  it("encodes the class filter after status and trigger", () => {
    expect(filtersToParams(filters).toString()).toBe(query);
  });

  it("round-trips", () => {
    expect(readFilters(new URLSearchParams(query))).toEqual(filters);
  });

  it("encodes a multi-word class in lowercase", () => {
    const f = { ...noFilters, classes: [FailureClass.RATE_LIMIT, FailureClass.TIMEOUT] };
    expect(filtersToParams(f).toString()).toBe("class=rate_limit&class=timeout");
    expect(readFilters(new URLSearchParams("class=rate_limit&class=timeout")).classes).toEqual(f.classes);
  });

  it("drops an unknown class", () => {
    expect(readFilters(new URLSearchParams("class=bogus")).classes).toEqual([]);
  });

  it("round-trips unspecified, the failures of unknown cause", () => {
    const f = { ...noFilters, classes: [FailureClass.UNSPECIFIED] };
    expect(filtersToParams(f).toString()).toBe("class=unspecified");
    expect(readFilters(new URLSearchParams("class=bogus&class=unspecified")).classes).toEqual([FailureClass.UNSPECIFIED]);
  });

  it("counts classes as a filter", () => {
    expect(isFiltered(noFilters, false)).toBe(false);
    expect(isFiltered({ ...noFilters, classes: [FailureClass.TIMEOUT] }, false)).toBe(true);
  });
});
