// The views of the run page, in display order. path is the last URL segment.
export const runTabs = [
  { path: "grid", label: "Grid" },
  { path: "graph", label: "Graph" },
  { path: "gantt", label: "Gantt" },
  { path: "details", label: "Details" },
] as const;

export type RunTab = (typeof runTabs)[number]["path"];
