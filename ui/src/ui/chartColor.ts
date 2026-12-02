import { statusStyle } from "../theme";

// statusColor is the colour token of a status (a run or task status label of
// src/status.ts): the state's solid fill, so a chart uses the same colours as
// the badges. Pair it with a legend: colour is never the only signal.
export function statusColor(status: string): string {
  return `state.${statusStyle(status).state}.solid`;
}
