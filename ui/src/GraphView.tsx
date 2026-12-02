import { Box, List, Text } from "@chakra-ui/react";
import { Background, BackgroundVariant, Controls, MarkerType, MiniMap, ReactFlow, type Edge } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { useMemo } from "react";

import { useColorMode } from "./colorMode";
import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { graphNodes, nodeTypes, type TaskFlowNode } from "./graphNodes";
import { kindLabel, type JobGraph } from "./spec";
import { taskStatus, type Tone } from "./status";
import { AppLink } from "./ui/AppLink";
import { StatusBadge } from "./ui/StatusBadge";

type Props = {
  graph: JobGraph;
  // Status of a task in a run; absent on a job's graph.
  statusOf?: (taskId: string) => [string, Tone];
  // Status of each task, by task ID, drawn on the node (palette, icon and
  // text) and in the list. A task without an entry, or not reached, is plain.
  statuses?: Record<string, TaskRunStatus>;
  // Link to a task's detail page.
  linkFor?: (taskId: string) => string;
  // Called with a task's ID when its node is clicked.
  onSelect?: (taskId: string) => void;
};

const edgeColor = "#94A3B8";
const minimapColor = (n: { data?: unknown }) => (n.data as TaskFlowNode["data"] | undefined)?.color ?? "#CBD5E1";

// GraphView draws a job's task graph and, below it, the same tasks as a list
// (readable on a phone and by screen readers).
export function GraphView({ graph, statusOf, statuses, linkFor, onSelect }: Props) {
  const { resolved } = useColorMode();
  const { nodes, edges } = useMemo(() => {
    const nodes = graphNodes(graph, statusOf, statuses);
    const edges: Edge[] = graph.edges.map((e) => ({
      id: `${e.from}->${e.to}`,
      source: e.from,
      target: e.to,
      animated: false,
      type: "smoothstep",
      style: { stroke: edgeColor, ...(e.conditional ? { strokeDasharray: "4 3" } : {}) },
      markerEnd: { type: MarkerType.ArrowClosed, color: edgeColor },
    }));
    return { nodes, edges };
  }, [graph, statusOf, statuses]);

  if (graph.tasks.length === 0) {
    return <Text color="fg.muted">This spec has no tasks.</Text>;
  }
  return (
    <div>
      <Box aria-hidden="true" h="360px" borderWidth="1px" borderColor="card.border" rounded="md" mb="3" overflow="hidden">
        <ReactFlow
          nodes={nodes}
          edges={edges}
          nodeTypes={nodeTypes}
          onNodeClick={onSelect ? (_, node) => onSelect(node.id) : undefined}
          colorMode={resolved}
          fitView
          nodesDraggable={false}
          nodesConnectable={false}
          proOptions={{ hideAttribution: true }}
        >
          <Background variant={BackgroundVariant.Dots} />
          <Controls showInteractive={false} position="bottom-left" />
          {/* Small, so it stays clear of the nodes in a 360 px pane; the
              default 200 x 150 covered the right-hand node. */}
          <MiniMap pannable zoomable position="bottom-right" nodeColor={minimapColor} style={{ width: 120, height: 72 }} />
        </ReactFlow>
      </Box>
      <List.Root aria-label="Tasks" ps="5" gap="1">
        {graph.tasks.map((t) => {
          const deps = graph.edges.filter((e) => e.to === t.id).map((e) => e.from);
          const given = statuses?.[t.id];
          const status = statusOf?.(t.id) ?? (given === undefined || given === TaskRunStatus.UNSPECIFIED ? undefined : taskStatus(given));
          return (
            <List.Item key={t.id}>
              {linkFor ? (
                <AppLink to={linkFor(t.id)}>{t.id}</AppLink>
              ) : (
                <Text as="strong">{t.id}</Text>
              )}{" "}
              <Text as="span" color="fg.muted">
                {kindLabel(t.kind)}
                {t.fanOut ? ", fan-out" : ""}
                {deps.length > 0 ? `, after ${deps.join(", ")}` : ""}
              </Text>{" "}
              {status && <StatusBadge status={status[0]} />}
            </List.Item>
          );
        })}
      </List.Root>
    </div>
  );
}
