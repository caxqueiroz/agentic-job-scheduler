import { Icon } from "@chakra-ui/react";
import type { Node } from "@xyflow/react";
import type { CSSProperties, ReactNode } from "react";

import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { layout, type JobGraph } from "./spec";
import { taskStatus, type Tone } from "./status";
import { statusStyle } from "./theme";

// cssVar is the CSS variable Chakra defines for a colour token.
const cssVar = (token: string) => `var(--chakra-colors-${token.replaceAll(".", "-")})`;

// nodeStyle colours a node from its status's tokens, so both themes work.
function nodeStyle(label: string): CSSProperties {
  const base = { fontSize: "0.8rem", borderWidth: 1, borderStyle: "solid" } as const;
  if (label === "") {
    return { ...base, borderColor: cssVar("border"), background: cssVar("bg"), color: cssVar("fg") };
  }
  const { palette } = statusStyle(label);
  return {
    ...base,
    borderColor: cssVar(`status.${palette}.border`),
    background: cssVar(`status.${palette}.bg`),
    color: cssVar(`status.${palette}.fg`),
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

// graphNodes is the React Flow nodes of a graph, coloured by task status. A
// node with a status also shows its icon and text, so colour is never the only
// signal.
export function graphNodes(
  graph: JobGraph,
  statusOf?: (taskId: string) => [string, Tone],
  statuses?: Record<string, TaskRunStatus>,
): Node[] {
  const pos = layout(graph);
  return graph.tasks.map((t) => {
    const label = statusLabel(t.id, statusOf, statuses);
    const text = `${t.id}${t.fanOut ? " ×n" : ""}${label ? ` · ${label}` : ""}`;
    const content: ReactNode = label ? (
      <span style={{ display: "inline-flex", alignItems: "center", gap: "0.25rem" }}>
        <Icon as={statusStyle(label).icon} aria-hidden="true" boxSize="3.5" />
        {text}
      </span>
    ) : (
      text
    );
    return {
      id: t.id,
      position: pos.get(t.id) ?? { x: 0, y: 0 },
      data: { label: content },
      style: nodeStyle(label),
      connectable: false,
    };
  });
}
