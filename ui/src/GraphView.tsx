import { Background, Controls, MarkerType, ReactFlow, type Edge, type Node } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { useMemo } from "react";
import { Link } from "react-router";

import { Badge } from "./components";
import { kindLabel, layout, type JobGraph } from "./spec";
import type { Tone } from "./status";

type Props = {
  graph: JobGraph;
  // Status of a task in a run; absent on a job's graph.
  statusOf?: (taskId: string) => [string, Tone];
  // Link to a task's detail page.
  linkFor?: (taskId: string) => string;
};

// GraphView draws a job's task graph and, below it, the same tasks as a list
// (readable on a phone and by screen readers).
export function GraphView({ graph, statusOf, linkFor }: Props) {
  const { nodes, edges } = useMemo(() => {
    const pos = layout(graph);
    const nodes: Node[] = graph.tasks.map((t) => {
      const [label, tone] = statusOf?.(t.id) ?? ["", "neutral"];
      return {
        id: t.id,
        position: pos.get(t.id) ?? { x: 0, y: 0 },
        data: { label: `${t.id}${t.fanOut ? " ×n" : ""}${label ? ` · ${label}` : ""}` },
        className: `node node-${tone}`,
        connectable: false,
      };
    });
    const edges: Edge[] = graph.edges.map((e) => ({
      id: `${e.from}->${e.to}`,
      source: e.from,
      target: e.to,
      animated: false,
      style: e.conditional ? { strokeDasharray: "4 3" } : undefined,
      markerEnd: { type: MarkerType.ArrowClosed },
    }));
    return { nodes, edges };
  }, [graph, statusOf]);

  if (graph.tasks.length === 0) {
    return <p className="muted">This spec has no tasks.</p>;
  }
  return (
    <div>
      <div className="graph" aria-hidden="true">
        <ReactFlow
          nodes={nodes}
          edges={edges}
          fitView
          nodesDraggable={false}
          nodesConnectable={false}
          proOptions={{ hideAttribution: true }}
        >
          <Background />
          <Controls showInteractive={false} />
        </ReactFlow>
      </div>
      <ul className="task-list" aria-label="Tasks">
        {graph.tasks.map((t) => {
          const deps = graph.edges.filter((e) => e.to === t.id).map((e) => e.from);
          const status = statusOf?.(t.id);
          return (
            <li key={t.id}>
              {linkFor ? <Link to={linkFor(t.id)}>{t.id}</Link> : <strong>{t.id}</strong>}{" "}
              <span className="muted">
                {kindLabel(t.kind)}
                {t.fanOut ? ", fan-out" : ""}
                {deps.length > 0 ? `, after ${deps.join(", ")}` : ""}
              </span>{" "}
              {status && <Badge label={status[0]} tone={status[1]} />}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
