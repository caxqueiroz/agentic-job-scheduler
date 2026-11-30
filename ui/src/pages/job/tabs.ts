// The tabs of the job page's right pane, in display order. path is the last
// URL segment. The grid and the graph are the left pane (?pane=), not tabs.
export const jobTabs = [
  { path: "overview", label: "Overview" },
  { path: "runs", label: "Runs" },
  { path: "schedule", label: "Schedule" },
  { path: "events", label: "Events" },
  { path: "code", label: "Code" },
  { path: "versions", label: "Versions" },
  { path: "details", label: "Details" },
] as const;

export type JobTab = (typeof jobTabs)[number]["path"];
