import type { IconType } from "react-icons";
import { LuCircleCheck, LuCircleHelp, LuCircleMinus, LuCircleX, LuTriangleAlert } from "react-icons/lu";

import { HealthState } from "../gen/ajs/v1/insights_pb";
import type { StatusPalette } from "../theme";

// healthLabels are the seven components in the order the API lists them, with
// the name people see. Shared by the Home card and the Admin About tab.
export const healthLabels: [string, string][] = [
  ["api", "API"],
  ["postgres", "Postgres"],
  ["temporal", "Temporal"],
  ["orchestrator", "Orchestrator"],
  ["run_reconciler", "Run reconciler"],
  ["schedule_reconciler", "Schedule reconciler"],
  ["slack_sender", "Slack alerts"],
];

export const states: Record<HealthState, { word: string; icon: IconType; palette: StatusPalette }> = {
  [HealthState.UNSPECIFIED]: {
    word: "Unknown",
    icon: LuCircleHelp,
    palette: "gray",
  },
  [HealthState.OK]: { word: "OK", icon: LuCircleCheck, palette: "green" },
  [HealthState.DEGRADED]: {
    word: "Degraded",
    icon: LuTriangleAlert,
    palette: "orange",
  },
  [HealthState.DOWN]: { word: "Down", icon: LuCircleX, palette: "red" },
  [HealthState.UNKNOWN]: {
    word: "Unknown",
    icon: LuCircleHelp,
    palette: "gray",
  },
  [HealthState.OFF]: { word: "Off", icon: LuCircleMinus, palette: "gray" },
};

// healthWord is the word for a state: "OK", "Degraded", "Down", "Off" or "Unknown".
export const healthWord = (state: HealthState): string => (states[state] ?? states[HealthState.UNSPECIFIED]).word;
