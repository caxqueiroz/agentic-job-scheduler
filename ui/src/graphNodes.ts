import type { Node } from "@xyflow/react";
import type { CSSProperties } from "react";

import { layout, type JobGraph } from "./spec";
import type { Tone } from "./status";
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

// graphNodes is the React Flow nodes of a graph, coloured by task status.
export function graphNodes(graph: JobGraph, statusOf?: (taskId: string) => [string, Tone]): Node[] {
  const pos = layout(graph);
  return graph.tasks.map((t) => {
    const label = statusOf?.(t.id)[0] ?? "";
    return {
      id: t.id,
      position: pos.get(t.id) ?? { x: 0, y: 0 },
      data: { label: `${t.id}${t.fanOut ? " ×n" : ""}${label ? ` · ${label}` : ""}` },
      style: nodeStyle(label),
      connectable: false,
    };
  });
}
