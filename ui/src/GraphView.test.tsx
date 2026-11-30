import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { GraphView } from "./GraphView";
import { graphNodes } from "./graphNodes";
import type { JobGraph } from "./spec";
import { renderApp } from "./test/render";

const graph = {
  tasks: [
    { id: "extract", kind: 0, fanOut: false },
    { id: "load", kind: 0, fanOut: true },
  ],
  edges: [{ from: "extract", to: "load", conditional: false }],
} as JobGraph;

const statusOf = (id: string): [string, "ok"] => [id === "load" ? "failed" : "succeeded", "ok"];

describe("GraphView", () => {
  it("graphNodesUseStatusColours: a failed node's style uses the failed status token", () => {
    const nodes = graphNodes(graph, statusOf);
    const load = nodes.find((n) => n.id === "load");
    expect(load?.style).toMatchObject({
      borderColor: "var(--chakra-colors-status-red-border)",
      background: "var(--chakra-colors-status-red-bg)",
      color: "var(--chakra-colors-status-red-fg)",
    });
    expect(nodes.find((n) => n.id === "extract")?.style?.borderColor).toBe("var(--chakra-colors-status-green-border)");
  });

  it("gives a node without a status a neutral style", () => {
    const nodes = graphNodes(graph, undefined);
    expect(nodes[0].style?.borderColor).toBe("var(--chakra-colors-border)");
  });

  it("lists the tasks with their status badge", () => {
    renderApp(<GraphView graph={graph} statusOf={statusOf} linkFor={(id) => `/t/${id}`} />);
    const list = screen.getByRole("list", { name: "Tasks" });
    expect(list).toHaveTextContent("load");
    expect(screen.getByText("failed")).toHaveClass("badge");
  });
});
