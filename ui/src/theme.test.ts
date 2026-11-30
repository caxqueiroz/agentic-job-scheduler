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
import { approvalStatus, eventWaitStatus, runStatus, summaryLabel, taskStatus, type Completion } from "./status";
import { stateNames, stateSolid, statusPalettes, statusStyle, statusTokens, system } from "./theme";
import { renderApp } from "./test/render";
import { rootToken } from "./test/style";

const numeric = (e: Record<string, string | number>) =>
  Object.values(e).filter((v): v is number => typeof v === "number");

// The dynamic labels summaryLabel produces for tasks and fan-outs.
const T = TaskRunStatus;
const open: Completion = { runFinished: false, runSucceeded: false, downstreamStarted: false, upstreamFailed: false };
const done: Completion = { runFinished: true, runSucceeded: true, downstreamStarted: true, upstreamFailed: false };
const stopped: Completion = { runFinished: true, runSucceeded: false, downstreamStarted: false, upstreamFailed: false };
const summaryLabels = [
  summaryLabel(undefined, false),
  summaryLabel(undefined, true, open),
  summaryLabel(undefined, true, done),
  summaryLabel({ instances: [T.SUCCEEDED, T.RUNNING] }, true, open),
  summaryLabel({ instances: [T.SUCCEEDED, T.FAILED] }, true, open),
  summaryLabel({ instances: [T.SUCCEEDED, T.SUCCEEDED] }, true, done),
  summaryLabel({ instances: [T.SUCCEEDED, T.FAILED] }, true, done),
  summaryLabel({ instances: [T.CANCELLED, T.SUCCEEDED] }, true, done),
  summaryLabel({ task: T.FAILED, instances: [], retrying: 1 }, false, open),
  summaryLabel(undefined, false, { ...stopped, upstreamFailed: true }),
  summaryLabel(undefined, false, stopped),
].map(([label]) => label);

const labels = new Set<string>([
  ...summaryLabels,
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

  it.each([
    ["not started", "gray"],
    ["succeeded (no items)", "green"],
    ["running (1 done so far)", "blue"],
    ["failing (3 done so far)", "red"],
    ["succeeded (3/3)", "green"],
    ["failed (2/3)", "red"],
    ["waiting for approval", "purple"],
  ])("maps %s to %s", (label, palette) => {
    expect(statusStyle(label).palette).toBe(palette);
    expect(statusStyle(label).label).toBe(label);
    expect(statusStyle(label).icon).not.toBe(statusStyle("weird").icon);
  });

  it("derives the dynamic labels from status.ts", () => {
    expect(summaryLabels).toContain("failing (2 done so far)");
    expect(summaryLabels).toContain("failed (2/2)");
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

// WCAG relative luminance and contrast ratio of two #rrggbb colours.
function luminance(hex: string): number {
  const n = parseInt(hex.trim().slice(1), 16);
  const [r, g, b] = [n >> 16, (n >> 8) & 255, n & 255].map((c) => {
    const v = c / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

describe("error text", () => {
  // Error text sits on the page (failure explanation), on panels (sign-in,
  // the palette) and in a Code block (the task page's Error).
  const backgrounds = ["--chakra-colors-bg", "--chakra-colors-bg-panel", "--chakra-colors-gray-subtle"];

  it.each(["light", "dark"])("meets AA (4.5:1) on every background in %s mode", (mode) => {
    localStorage.setItem(colorModeKey, mode);
    renderApp(createElement("p", null, "text"));
    expect(document.documentElement).toHaveClass(mode);
    const fg = rootToken("--chakra-colors-fg-error");
    for (const bg of backgrounds) {
      const ratio = contrast(fg, rootToken(bg));
      expect(ratio, `fg.error ${fg} on ${bg} ${rootToken(bg)}: ${ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("keeps the rest of fg", () => {
    renderApp(createElement("p", null, "text"));
    expect(rootToken("--chakra-colors-fg")).toBe("#09090B");
    expect(rootToken("--chakra-colors-fg-muted")).toBe("#52525b");
  });
});

describe("warning text", () => {
  // Warning text (the scheduler's calendar warnings) sits on cards and the page.
  it.each(["light", "dark"])("meets AA (4.5:1) on cards and the page in %s mode", (mode) => {
    localStorage.setItem(colorModeKey, mode);
    renderApp(createElement("p", null, "text"));
    const fg = rootToken("--chakra-colors-fg-warning");
    for (const bg of ["--chakra-colors-bg", "--chakra-colors-card-bg"]) {
      const ratio = contrast(fg, rootToken(bg));
      expect(ratio, `fg.warning ${fg} on ${bg} ${rootToken(bg)}: ${ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
    }
  });
});

describe("Airflow state colours", () => {
  it.each([
    ["succeeded", "succeeded", "#008000"],
    ["failed", "failed", "#DC2626"],
    ["running", "running", "#07819E"],
    ["pending", "queued", "#78716C"],
    ["queued", "queued", "#78716C"],
    ["waiting for approval", "waiting", "#9333EA"],
    ["waiting for event", "waiting", "#9333EA"],
    ["cancelled", "cancelled", "#64748B"],
    ["cancelling", "cancelled", "#64748B"],
    ["skipped", "skipped", "#DB2777"],
    ["retrying", "retrying", "#9F6C03"],
    ["upstream failed", "upstream_failed", "#CD4D0A"],
    ["failing (2 done so far)", "failed", "#DC2626"],
    ["unknown", "unknown", "#CBD5E1"],
    ["weird", "unknown", "#CBD5E1"],
  ])("maps %s to state %s (%s)", (label, state, hex) => {
    const s = statusStyle(label);
    expect(s.state).toBe(state);
    expect(s.color).toBe(hex);
    expect(stateSolid[s.state]).toBe(hex);
    expect(s.icon).toBeTypeOf("function");
  });

  it("gives each filled state its own icon", () => {
    const icons = ["succeeded", "failed", "running", "pending", "waiting", "cancelled", "skipped", "retrying", "upstream failed"].map(
      (l) => statusStyle(l).icon,
    );
    expect(new Set(icons).size).toBe(icons.length);
  });

  it.each(stateNames.filter((n) => n !== "unknown"))("white on %s reaches 4.5:1 in both modes", (name) => {
    for (const mode of ["light", "dark"]) {
      localStorage.setItem(colorModeKey, mode);
      renderApp(createElement("p", null, "text"));
      expect(document.documentElement).toHaveClass(mode);
      const solid = rootToken(`--chakra-colors-state-${name}-solid`);
      expect(solid.toLowerCase()).toBe(stateSolid[name].toLowerCase());
      expect(contrast("#ffffff", solid)).toBeGreaterThanOrEqual(4.5);
    }
  });

  it.each(["light", "dark"])("defines the layout tokens in %s mode", (mode) => {
    localStorage.setItem(colorModeKey, mode);
    renderApp(createElement("p", null, "text"));
    const expected = {
      light: { "brand-solid": "#2B4C7E", "rail-bg": "#E8EEF6", "card-bg": "#FFFFFF", "card-border": "#E2E8F0", link: "#1D4ED8" },
      dark: { "brand-solid": "#3B6CB4", "rail-bg": "#0F172A", "card-bg": "#111827", "card-border": "#1F2937", link: "#60A5FA" },
    }[mode as "light"];
    for (const [k, v] of Object.entries(expected)) {
      expect(rootToken(`--chakra-colors-${k}`).toLowerCase(), k).toBe(v.toLowerCase());
    }
    for (const k of ["brand-tint", "rail-active"]) {
      expect(rootToken(`--chakra-colors-${k}`), k).toMatch(/^#/);
    }
  });

  it("links and cards read well: link 4.5:1 on its card, both modes", () => {
    for (const mode of ["light", "dark"]) {
      localStorage.setItem(colorModeKey, mode);
      renderApp(createElement("p", null, "text"));
      expect(contrast(rootToken("--chakra-colors-link"), rootToken("--chakra-colors-card-bg"))).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("sets Inter with a system fallback, 14px body and 13px tables, no font file", () => {
    expect(system.token("fonts.body")).toBeTruthy();
    const fonts = JSON.stringify(system._config.theme?.tokens?.fonts);
    expect(fonts).toContain("Inter");
    expect(fonts).toContain("system-ui");
    const g = system._config.globalCss as unknown as Record<string, Record<string, string>>;
    expect(g.body.fontSize).toBe("14px");
    expect(g.table.fontSize).toBe("13px");
  });
});

describe("task states beyond an attempt's own", () => {
  it.each([
    ["retrying", "retrying"],
    ["upstream failed", "upstream_failed"],
    ["did not run", "unknown"],
  ])("draws %s in the %s state", (label, state) => {
    expect(summaryLabels).toContain(label);
    expect(statusStyle(label).state).toBe(state);
  });
});
