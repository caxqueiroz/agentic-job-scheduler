import { useOutletContext } from "react-router";

import type { Run } from "../../gen/ajs/v1/run_pb";
import type { RunData } from "./useRun";

// What the shell gives each view through the Outlet: the run, loaded.
export type RunContext = Omit<RunData, "run"> & { run: Run };

// useRunContext is the run of the page a view is shown in.
export function useRunContext(): RunContext {
  return useOutletContext<RunContext>();
}
