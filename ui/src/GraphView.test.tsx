import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { GraphView } from "./GraphView";
import { TaskKind } from "./gen/ajs/v1/jobspec_pb";
import { graphNodes } from "./graphNodes";
import type { JobGraph } from "./spec";
import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { renderApp } from "./test/render";

const graph = {
  tasks: [
    { id: "extract", kind: TaskKind.PYTHON, fanOut: false },
    { id: "load", kind: TaskKind.PYTHON, fanOut: true },
  ],
  edges: [{ from: "extract", to: "load", conditional: false }],
} as JobGraph;

const statusOf = (id: string): [string, "ok"] => [id === "load" ? "failed" : "succeeded", "ok"];

describe("GraphView", () => {
  it("draws a node as a white box with a 2 px border in its state colour", () => {
    const nodes = graphNodes(graph, statusOf);
    const load = nodes.find((n) => n.id === "load");
    expect(load?.type).toBe("task");
    expect(load?.style).toMatchObject({
      width: 180,
      height: 52,
      borderWidth: 2,
      borderStyle: "solid",
      borderColor: "var(--chakra-colors-state-failed-solid)",
      background: "var(--chakra-colors-card-bg)",
    });
    expect(nodes.find((n) => n.id === "extract")?.style?.borderColor).toBe("var(--chakra-colors-state-succeeded-solid)");
  });

  it("gives each node its size, so the minimap can draw it", () => {
    for (const n of graphNodes(graph, statusOf)) {
      expect({ width: n.width, height: n.height }).toEqual({ width: 180, height: 52 });
    }
  });

  it("gives a node without a status the neutral outline state", () => {
    const nodes = graphNodes(graph, undefined);
    expect(nodes[0].style?.borderColor).toBe("var(--chakra-colors-state-unknown-solid)");
    expect(nodes[0].data.status).toBe("");
  });

  it("shows the task ID, the kind and a status badge in each node", () => {
    renderApp(<GraphView graph={graph} statusOf={statusOf} />);
    expect(screen.getAllByText("extract")).toHaveLength(2);
    expect(screen.getByText("load ×n", { selector: "p" })).toBeInTheDocument();
    expect(screen.getAllByText("python").length).toBeGreaterThanOrEqual(2);
    // One badge in a node, one in the task list, per task.
    expect(screen.getAllByText("failed")).toHaveLength(2);
    expect(screen.getAllByText("failed")[0]).toHaveClass("badge");
  });

  it("calls onSelect with the task ID when a node is clicked", () => {
    const onSelect = vi.fn();
    renderApp(<GraphView graph={graph} onSelect={onSelect} />);
    fireEvent.click(screen.getByText("extract", { selector: "p" }));
    expect(onSelect).toHaveBeenCalledWith("extract");
  });

  it("lists the tasks with their status badge", () => {
    renderApp(<GraphView graph={graph} statusOf={statusOf} linkFor={(id) => `/t/${id}`} />);
    const list = screen.getByRole("list", { name: "Tasks" });
    expect(list).toHaveTextContent("load");
    expect(list.querySelectorAll(".badge")).toHaveLength(2);
  });

  describe("statuses", () => {
    const statuses = { extract: TaskRunStatus.SUCCEEDED, load: TaskRunStatus.FAILED };

    it("colours a node by its task status", () => {
      const load = graphNodes(graph, undefined, statuses).find((n) => n.id === "load")!;
      expect(load.style?.borderColor).toBe("var(--chakra-colors-state-failed-solid)");
      expect(load.data).toMatchObject({ status: "failed", fanOut: true, kind: "python" });
    });

    it("leaves a task without a status, or a status of not reached, neutral", () => {
      const cases: Record<string, TaskRunStatus>[] = [{ load: TaskRunStatus.FAILED }, { extract: TaskRunStatus.UNSPECIFIED }];
      for (const sts of cases) {
        const extract = graphNodes(graph, undefined, sts).find((n) => n.id === "extract")!;
        expect(extract.style?.borderColor).toBe("var(--chakra-colors-state-unknown-solid)");
        expect(extract.data.status).toBe("");
      }
    });

    it("marks the failed task in the task list", () => {
      renderApp(<GraphView graph={graph} statuses={statuses} />);
      const list = screen.getByRole("list", { name: "Tasks" });
      expect(list.querySelectorAll(".badge")).toHaveLength(2);
    });

    it("shows no status badge without the prop", () => {
      renderApp(<GraphView graph={graph} />);
      expect(document.querySelectorAll(".badge")).toHaveLength(0);
    });
  });
});
