import { renderHook, act } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { ColorModeProvider, colorModeKey, useColorMode } from "./colorMode";
import {
  ApprovalStatus,
  EventWaitStatus,
  RunStatus,
  TaskRunStatus,
} from "./gen/ajs/v1/run_pb";
import { approvalStatus, eventWaitStatus, runStatus, taskStatus } from "./status";
import { statusPalettes, statusStyle, statusTokens, system } from "./theme";

const numeric = (e: Record<string, string | number>) =>
  Object.values(e).filter((v): v is number => typeof v === "number");

const labels = new Set<string>([
  "late",
  "waiting for event",
  "waiting for approval",
  ...numeric(RunStatus).map((s) => runStatus(s)[0]),
  ...numeric(TaskRunStatus).map((s) => taskStatus(s)[0]),
  ...numeric(ApprovalStatus).map((s) => approvalStatus(s)[0]),
  ...numeric(EventWaitStatus).map((s) => eventWaitStatus(s)[0]),
]);

describe("statusStyle", () => {
  it.each([...labels])("covers %s with a palette, icon and label", (label) => {
    const s = statusStyle(label);
    expect(statusPalettes).toContain(s.palette);
    expect(s.icon).toBeTypeOf("function");
    expect(s.label).toBe(label);
    if (label !== "unknown") {
      expect(s.icon).not.toBe(statusStyle("weird").icon);
    }
  });

  it("gives an unknown status a neutral style", () => {
    const s = statusStyle("weird");
    expect(s).toMatchObject({ palette: "gray", label: "weird" });
    expect(s.icon).toBeTypeOf("function");
  });

  it("uses the agreed palettes", () => {
    const palettes = Object.fromEntries(
      ["succeeded", "failed", "running", "pending", "cancelled", "cancelling", "late", "waiting"].map((l) => [
        l,
        statusStyle(l).palette,
      ]),
    );
    expect(palettes).toEqual({
      succeeded: "green",
      failed: "red",
      running: "blue",
      pending: "gray",
      cancelled: "gray",
      cancelling: "orange",
      late: "orange",
      waiting: "purple",
    });
  });
});

describe("status tokens", () => {
  it.each([...labels])("%s has differing light and dark backgrounds", (label) => {
    const palette = statusStyle(label).palette;
    for (const part of ["fg", "bg", "border"]) {
      expect(statusTokens[palette][part as "fg"]).toBeDefined();
    }
    const bg = statusTokens[palette].bg.value;
    expect(bg._light).not.toBe(bg._dark);
  });

  it("resolves to CSS variables", () => {
    expect(system.token("colors.status.green.bg")).toBeTruthy();
  });
});

describe("useColorMode", () => {
  const wrapper = ({ children }: { children: ReactNode }) =>
    createElement(ColorModeProvider, null, children);

  it("defaults to system", () => {
    const { result } = renderHook(() => useColorMode(), { wrapper });
    expect(result.current.mode).toBe("system");
  });

  it("setMode('dark') sets the class on <html> and stores the choice", () => {
    const { result } = renderHook(() => useColorMode(), { wrapper });
    act(() => result.current.setMode("dark"));
    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem(colorModeKey)).toBe("dark");
    expect(result.current.mode).toBe("dark");
    expect(result.current.resolved).toBe("dark");
  });
});
