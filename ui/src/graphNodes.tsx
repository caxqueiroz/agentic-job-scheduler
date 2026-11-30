import type { Node } from "@xyflow/react";
import type { CSSProperties } from "react";

import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { kindLabel, layout, type JobGraph } from "./spec";
import { taskStatus, type Tone } from "./status";
import { statusStyle } from "./theme";
import { TaskNode } from "./TaskNode";

// The size of a node, in pixels (layout()'s 220 x 90 grid leaves gaps).
export const nodeWidth = 180;
export const nodeHeight = 52;

// cssVar is the CSS variable Chakra defines for a colour token.
const cssVar = (token: string) => `var(--chakra-colors-${token.replaceAll(".", "-")})`;

export type TaskNodeData = {
  id: string;
  kind: string;
  fanOut: boolean;
  // The task's status label; "" for none (a job's graph, or a task not reached).
  status: string;
  // The hex colour of its state, for the minimap.
  color: string;
  [key: string]: unknown;
};

export type TaskFlowNode = Node<TaskNodeData, "task">;

// nodeStyle is the box of a node: white, with a 2 px border in the state colour.
function nodeStyle(status: string): CSSProperties {
  const state = status === "" ? "unknown" : statusStyle(status).state;
  return {
    width: nodeWidth,
    height: nodeHeight,
    boxSizing: "border-box",
    borderWidth: 2,
    borderStyle: "solid",
    borderRadius: 6,
    borderColor: cssVar(`state.${state}.solid`),
    background: cssVar("card.bg"),
    color: cssVar("fg"),
  };
}

// statusLabel is the label of a task's status: from statusOf (a run's task
// summary), else from statuses (a task run status); "" for none. A task that
// was not reached (unspecified) has none.
function statusLabel(
  id: string,
  statusOf?: (taskId: string) => [string, Tone],
  statuses?: Record<string, TaskRunStatus>,
): string {
  const given = statusOf?.(id)[0];
  if (given) return given;
  const s = statuses?.[id];
  return s === undefined || s === TaskRunStatus.UNSPECIFIED ? "" : taskStatus(s)[0];
}

// graphNodes is the React Flow nodes of a graph. Each is a task node: its ID,
// its kind and, with a status, a badge (icon and text, so colour is never the
// only signal) and a border in the state colour.
export function graphNodes(
  graph: JobGraph,
  statusOf?: (taskId: string) => [string, Tone],
  statuses?: Record<string, TaskRunStatus>,
): TaskFlowNode[] {
  const pos = layout(graph);
  return graph.tasks.map((t) => {
    const status = statusLabel(t.id, statusOf, statuses);
    return {
      id: t.id,
      type: "task",
      position: pos.get(t.id) ?? { x: 0, y: 0 },
      data: {
        id: t.id,
        kind: kindLabel(t.kind),
        fanOut: t.fanOut,
        status,
        color: status === "" ? "#CBD5E1" : statusStyle(status).color,
      },
      style: nodeStyle(status),
      // The size on the node itself, not only in its style: the minimap
      // draws only nodes whose size React Flow knows.
      width: nodeWidth,
      height: nodeHeight,
      connectable: false,
    };
  });
}

export const nodeTypes = { task: TaskNode };
