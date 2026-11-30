import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { localDayKey, relativeTime, stamp, stampOf, utcTitle, zoneTime } from "./time";

const now = new Date("2026-12-01T12:00:00Z");
const at = (ms: number) => new Date(now.getTime() + ms);
const s = 1000;
const m = 60 * s;
const h = 60 * m;
const d = 24 * h;

describe("relativeTime", () => {
  it.each([
    ["now", 0, "now"],
    ["30 s ahead is now", 30 * s, "now"],
    ["30 s ago is now", -30 * s, "now"],
    ["in minutes", 5 * m, "in 5m"],
    ["in hours and minutes", 3 * h + 5 * m, "in 3h 5m"],
    ["in days and hours", 2 * d + 4 * h, "in 2d 4h"],
    ["whole hours drop minutes", 2 * h, "in 2h"],
    ["days keep at most two units", 2 * d + 4 * h + 7 * m, "in 2d 4h"],
    ["minutes ago", -4 * m, "4m ago"],
    ["days and hours ago", -(d + 2 * h), "1d 2h ago"],
    ["a missing middle unit is not skipped over", d + 5 * m, "in 1d"],
  ])("%s", (_name, delta, want) => {
    expect(relativeTime(at(delta), now)).toBe(want);
  });
});

describe("utcTitle", () => {
  it("writes the instant in UTC", () => {
    expect(utcTitle(new Date("2026-12-01T13:00:00Z"))).toBe("2026-12-01 13:00 UTC");
  });
});

describe("zoneTime", () => {
  it("writes the wall time in the given zone", () => {
    expect(zoneTime(new Date("2026-12-01T13:00:00Z"), "America/Sao_Paulo")).toBe("10:00 America/Sao_Paulo");
  });
});

describe("localDayKey", () => {
  it("is the date in the browser zone as YYYY-MM-DD", () => {
    const x = new Date(2026, 0, 5, 23, 30);
    expect(localDayKey(x)).toBe("2026-01-05");
  });
});

describe("stamp", () => {
  // vitest runs in America/Sao_Paulo (UTC-3).
  const at = new Date(Date.UTC(2026, 0, 2, 9, 0, 5));

  it("writes an instant as YYYY-MM-DD HH:mm:ss in the browser's zone", () => {
    expect(stamp(at)).toBe("2026-01-02 06:00:05");
    expect(stamp(at.getTime())).toBe("2026-01-02 06:00:05");
    expect(stamp(at, { seconds: false })).toBe("2026-01-02 06:00");
    expect(stampOf(timestampFromMs(at.getTime()))).toBe("2026-01-02 06:00:05");
    expect(stampOf(undefined)).toBe("—");
  });

  it("is the only copy: no other source writes its own stamp or a locale time", () => {
    const sources = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./gen/**", "!./**/*.test.{ts,tsx}"], {
      query: "?raw",
      import: "default",
      eager: true,
    });
    const copy = /getDate\(\)\)\} \$\{pad\(/;
    const offenders = Object.entries(sources)
      .filter(([path, src]) => path !== "./time.ts" && (copy.test(src) || /formatTime\(/.test(src) || /toLocaleString\(\)/.test(src)))
      .map(([path]) => path);
    expect(offenders).toEqual([]);
  });
});
