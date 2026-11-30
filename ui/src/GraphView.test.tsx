import { screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { GraphView } from "./GraphView";
import { graphNodes } from "./graphNodes";
import type { JobGraph } from "./spec";
import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { iconPaths } from "./test/icons";
import { renderApp } from "./test/render";
import { statusStyle } from "./theme";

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

  describe("statuses", () => {
    const statuses = { extract: TaskRunStatus.SUCCEEDED, load: TaskRunStatus.FAILED };

    it("fills a node with the palette of its status and shows its icon and text", () => {
      const nodes = graphNodes(graph, undefined, statuses);
      const load = nodes.find((n) => n.id === "load")!;
      expect(load.style).toMatchObject({
        borderColor: "var(--chakra-colors-status-red-border)",
        background: "var(--chakra-colors-status-red-bg)",
        color: "var(--chakra-colors-status-red-fg)",
      });
      const { container } = renderApp(<div>{load.data.label as ReactNode}</div>);
      expect(container).toHaveTextContent("load ×n · failed");
      expect(container.querySelector("svg")?.innerHTML).toBe(iconPaths(statusStyle("failed").icon));
    });

    it("leaves a task without a status, or a status of not reached, neutral and iconless", () => {
      const cases: Record<string, TaskRunStatus>[] = [{ load: TaskRunStatus.FAILED }, { extract: TaskRunStatus.UNSPECIFIED }];
      for (const sts of cases) {
        const extract = graphNodes(graph, undefined, sts).find((n) => n.id === "extract")!;
        expect(extract.style?.borderColor).toBe("var(--chakra-colors-border)");
        expect(extract.data.label).toBe("extract");
      }
    });

    it("marks the failed task in the task list", () => {
      renderApp(<GraphView graph={graph} statuses={statuses} />);
      const list = screen.getByRole("list", { name: "Tasks" });
      expect(list.querySelectorAll(".badge")).toHaveLength(2);
      expect(screen.getByText("failed")).toHaveClass("badge");
    });

    it("shows no status icon or badge without the prop", () => {
      renderApp(<GraphView graph={graph} />);
      expect(screen.getByRole("list", { name: "Tasks" }).querySelectorAll(".badge, svg")).toHaveLength(0);
      const extract = graphNodes(graph).find((n) => n.id === "extract")!;
      expect(extract.data.label).toBe("extract");
    });
  });
});
