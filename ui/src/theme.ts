import { createSystem, defaultConfig, defineConfig, type SystemStyleObject } from "@chakra-ui/react";
import type { IconType } from "react-icons";
import {
  LuActivity,
  LuBan,
  LuCheck,
  LuCircleAlert,
  LuCircleDashed,
  LuCircleHelp,
  LuClock,
  LuHourglass,
  LuListStart,
  LuMail,
  LuOctagonAlert,
  LuRotateCw,
  LuSkipForward,
  LuTimerOff,
  LuUserCheck,
  LuX,
} from "react-icons/lu";

// One palette serves both themes; each status also has an icon and a label,
// so colour is never the only signal.
export const statusPalettes = ["green", "red", "blue", "gray", "orange", "purple"] as const;
export type StatusPalette = (typeof statusPalettes)[number];

function paletteTokens(palette: StatusPalette) {
  return {
    fg: { value: { _light: `{colors.${palette}.800}`, _dark: `{colors.${palette}.200}` } },
    bg: { value: { _light: `{colors.${palette}.100}`, _dark: `{colors.${palette}.900}` } },
    border: { value: { _light: `{colors.${palette}.300}`, _dark: `{colors.${palette}.700}` } },
  };
}

// The semantic tokens status.<palette>.{fg,bg,border}, light and dark.
export const statusTokens = Object.fromEntries(statusPalettes.map((p) => [p, paletteTokens(p)])) as Record<
  StatusPalette,
  ReturnType<typeof paletteTokens>
>;

// Airflow 3.4's state colours: a solid fill with white text and icon. White
// on each must reach 4.5:1 (theme.test.ts), so three of Airflow's hexes are
// darkened as little as needed: running #0891B2 -> #07819E, retrying #CA8A04
// -> #9F6C03, upstream failed #EA580C -> #CD4D0A. "unknown" is an outline
// state (light slate border, normal text), never a white-on-fill one.
export const stateSolid = {
  succeeded: "#008000",
  failed: "#DC2626",
  running: "#07819E",
  queued: "#78716C",
  waiting: "#9333EA",
  cancelled: "#64748B",
  skipped: "#DB2777",
  retrying: "#9F6C03",
  upstream_failed: "#CD4D0A",
  unknown: "#CBD5E1",
} as const;
export type StateName = keyof typeof stateSolid;
export const stateNames = Object.keys(stateSolid) as StateName[];

const stateTokens = Object.fromEntries(
  stateNames.map((n) => [n, { solid: { value: { _light: stateSolid[n], _dark: stateSolid[n] } } }]),
);

const config = defineConfig({
  globalCss: {
    body: { fontSize: "14px", lineHeight: "20px" },
    table: { fontSize: "13px", lineHeight: "20px" },
  },
  theme: {
    // Inter is a font stack only: no font file is bundled.
    tokens: {
      fonts: {
        body: { value: "Inter, system-ui, sans-serif" },
        heading: { value: "Inter, system-ui, sans-serif" },
      },
    },
    semanticTokens: {
      colors: {
        state: stateTokens,
        brand: {
          solid: { value: { _light: "#2B4C7E", _dark: "#3B6CB4" } },
          tint: { value: { _light: "#E3EBF6", _dark: "#1E2F4A" } },
        },
        rail: {
          bg: { value: { _light: "#E8EEF6", _dark: "#0F172A" } },
          active: { value: { _light: "#2B4C7E", _dark: "#3B6CB4" } },
        },
        card: {
          bg: { value: { _light: "#FFFFFF", _dark: "#111827" } },
          border: { value: { _light: "#E2E8F0", _dark: "#1F2937" } },
        },
        link: { value: { _light: "#1D4ED8", _dark: "#60A5FA" } },
        status: statusTokens,
        // Chakra's red.500/red.400 is 3.8:1 on white; these meet AA (4.5:1)
        // on the page, panels and Code blocks in both themes (theme.test.ts).
        // Likewise Chakra's orange.600 warning text is 3.6:1 on white; the
        // retrying amber (light) and amber.400 (dark) meet AA on the page and
        // on cards (theme.test.ts).
        fg: {
          error: { value: { _light: "{colors.red.700}", _dark: "{colors.red.300}" } },
          warning: { value: { _light: stateSolid.retrying, _dark: "#FBBF24" } },
        },
      },
    },
  },
});

export const system = createSystem(defaultConfig, config);

// linkStyle is how a link looks: the brand link colour (#1D4ED8, dark
// #60A5FA), plain at rest and underlined on hover and keyboard focus, as in
// Airflow. Links sit in tables, cards and crumbs, where an underline on every
// one is noise; the colour and the pointer carry the affordance.
export const linkStyle: SystemStyleObject = {
  color: "link",
  textDecoration: "none",
  textUnderlineOffset: "3px",
  _hover: { textDecoration: "underline" },
  _focusVisible: { textDecoration: "underline" },
};

// tableHead is a table's header cell, as DataTable draws it: 12 px semibold
// muted text on bg.subtle. Hand-rolled tables spread it on their headers.
export const tableHead = { fontSize: "12px", fontWeight: "600", color: "fg.muted", bg: "bg.subtle", h: "36px", py: "0" } as const;

export type StatusStyle = {
  palette: StatusPalette;
  icon: IconType;
  label: string;
  // The Airflow state the status belongs to and its solid fill (hex).
  state: StateName;
  color: string;
};

type Entry = { palette: StatusPalette; icon: IconType; state: StateName };

// Keyed by the labels of src/status.ts (runs, tasks, approvals, event waits)
// plus "late".
const statusStyles: Record<string, Entry> = {
  succeeded: { palette: "green", icon: LuCheck, state: "succeeded" },
  approved: { palette: "green", icon: LuUserCheck, state: "succeeded" },
  received: { palette: "green", icon: LuMail, state: "succeeded" },
  failed: { palette: "red", icon: LuX, state: "failed" },
  rejected: { palette: "red", icon: LuX, state: "failed" },
  running: { palette: "blue", icon: LuActivity, state: "running" },
  pending: { palette: "gray", icon: LuListStart, state: "queued" },
  queued: { palette: "gray", icon: LuListStart, state: "queued" },
  cancelled: { palette: "gray", icon: LuBan, state: "cancelled" },
  skipped: { palette: "gray", icon: LuSkipForward, state: "skipped" },
  cancelling: { palette: "orange", icon: LuOctagonAlert, state: "cancelled" },
  late: { palette: "orange", icon: LuClock, state: "retrying" },
  retrying: { palette: "orange", icon: LuRotateCw, state: "retrying" },
  "upstream failed": { palette: "orange", icon: LuCircleAlert, state: "upstream_failed" },
  "not started": { palette: "gray", icon: LuListStart, state: "queued" },
  // A task that never ran on a finished run: the outline "unknown" state.
  "did not run": { palette: "gray", icon: LuCircleDashed, state: "unknown" },
  failing: { palette: "red", icon: LuX, state: "failed" },
  "timed out": { palette: "orange", icon: LuTimerOff, state: "failed" },
  waiting: { palette: "purple", icon: LuHourglass, state: "waiting" },
  "waiting for event": { palette: "purple", icon: LuHourglass, state: "waiting" },
  "waiting for approval": { palette: "purple", icon: LuHourglass, state: "waiting" },
};

const neutral: Entry = { palette: "gray", icon: LuCircleHelp, state: "unknown" };

// statusStyle returns the palette, icon and label of a status; an unknown
// status gets a neutral style.
export function statusStyle(status: string): StatusStyle {
  // Dynamic labels such as "failing (3 done so far)" or "succeeded (3/3)"
  // follow their leading word; "succeeded (no items)" is a plain success.
  const lead = status.split(" (")[0];
  const key = [status, lead].find((k) => Object.hasOwn(statusStyles, k));
  const e = key === undefined ? neutral : statusStyles[key];
  return { ...e, label: status, color: stateSolid[e.state] };
}
