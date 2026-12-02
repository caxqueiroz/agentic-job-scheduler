import { Text } from "@chakra-ui/react";
import { useNavigate } from "react-router";

import { GraphView } from "../../GraphView";
import { useTaskState, type RunContext } from "./runContext";

// RunGraphView is the Graph pane: the run's own version DAG, coloured by
// each task's state. A node click opens the task.
export function RunGraphView({ ctx }: { ctx: RunContext }) {
  const navigate = useNavigate();
  const statusOf = useTaskState(ctx);
  if (!ctx.graph) {
    return (
      <Text color="fg.muted">
        {ctx.specLoading ? "Loading…" : "The graph is unavailable: this version's spec could not be read."}
      </Text>
    );
  }
  return (
    <GraphView
      graph={ctx.graph}
      statusOf={statusOf}
      linkFor={(id) => ctx.taskHref(id)}
      onSelect={(id) => navigate(ctx.taskHref(id))}
    />
  );
}
