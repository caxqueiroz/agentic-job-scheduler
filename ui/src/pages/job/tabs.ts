// The tabs of the job page, in display order. path is the last URL segment.
export const jobTabs = [
  { path: "overview", label: "Overview" },
  { path: "grid", label: "Grid" },
  { path: "graph", label: "Graph" },
  { path: "runs", label: "Runs" },
  { path: "schedule", label: "Schedule" },
  { path: "code", label: "Code" },
  { path: "versions", label: "Versions" },
  { path: "events", label: "Events" },
] as const;

export type JobTab = (typeof jobTabs)[number]["path"];
