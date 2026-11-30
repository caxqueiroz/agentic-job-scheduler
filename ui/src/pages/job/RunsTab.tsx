import { useParams } from "react-router";

import { RunsBrowser } from "../RunsPage";

// RunsTab lists the runs of the job, with the filters of the Runs page.
export function RunsTab() {
  const name = useParams().name ?? "";
  return <RunsBrowser fixedJob={name} />;
}
