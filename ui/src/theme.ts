import { createSystem, defaultConfig, defineConfig, type SystemStyleObject } from "@chakra-ui/react";
import type { IconType } from "react-icons";
import {
  LuBan,
  LuCircleAlert,
  LuCircleCheck,
  LuCircleHelp,
  LuCircleX,
  LuClock,
  LuHourglass,
  LuLoaderCircle,
  LuMail,
  LuOctagonAlert,
  LuSkipForward,
  LuTimerOff,
  LuUserCheck,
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

const config = defineConfig({
  theme: {
    semanticTokens: {
      colors: {
        status: statusTokens,
        // Chakra's red.500/red.400 is 3.8:1 on white; these meet AA (4.5:1)
        // on the page, panels and Code blocks in both themes (theme.test.ts).
        fg: { error: { value: { _light: "{colors.red.700}", _dark: "{colors.red.300}" } } },
      },
    },
  },
});

export const system = createSystem(defaultConfig, config);

// linkStyle is how a link looks: the blue accent, underlined in both themes,
// so a link reads as one in running text and on touch screens (no hover).
// blue.fg on the page is 9.3:1 (light) and 12.3:1 (dark).
export const linkStyle: SystemStyleObject = {
  colorPalette: "blue",
  color: "colorPalette.fg",
  textDecoration: "underline",
  textDecorationColor: "currentColor",
  textUnderlineOffset: "3px",
  _hover: { textDecoration: "underline", textDecorationColor: "currentColor", textDecorationThickness: "2px" },
  _focusVisible: { textDecorationThickness: "2px" },
};

export type StatusStyle = { palette: StatusPalette; icon: IconType; label: string };

// Keyed by the labels of src/status.ts (runs, tasks, approvals, event waits)
// plus "late".
const statusStyles: Record<string, Omit<StatusStyle, "label">> = {
  succeeded: { palette: "green", icon: LuCircleCheck },
  approved: { palette: "green", icon: LuUserCheck },
  received: { palette: "green", icon: LuMail },
  failed: { palette: "red", icon: LuCircleX },
  rejected: { palette: "red", icon: LuCircleX },
  running: { palette: "blue", icon: LuLoaderCircle },
  pending: { palette: "gray", icon: LuClock },
  cancelled: { palette: "gray", icon: LuBan },
  skipped: { palette: "gray", icon: LuSkipForward },
  cancelling: { palette: "orange", icon: LuOctagonAlert },
  late: { palette: "orange", icon: LuCircleAlert },
  "not started": { palette: "gray", icon: LuClock },
  failing: { palette: "red", icon: LuCircleX },
  "timed out": { palette: "orange", icon: LuTimerOff },
  waiting: { palette: "purple", icon: LuHourglass },
  "waiting for event": { palette: "purple", icon: LuHourglass },
  "waiting for approval": { palette: "purple", icon: LuHourglass },
};

const neutral: Omit<StatusStyle, "label"> = { palette: "gray", icon: LuCircleHelp };

// statusStyle returns the palette, icon and label of a status; an unknown
// status gets a neutral style.
export function statusStyle(status: string): StatusStyle {
  // Dynamic labels such as "failing (3 done so far)" or "succeeded (3/3)"
  // follow their leading word; "succeeded (no items)" is a plain success.
  const lead = status.split(" (")[0];
  const key = [status, lead].find((k) => Object.hasOwn(statusStyles, k));
  return { ...(key === undefined ? neutral : statusStyles[key]), label: status };
}
