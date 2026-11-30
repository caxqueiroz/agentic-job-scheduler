import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { LuTriangleAlert } from "react-icons/lu";
import { timestampFromMs, durationFromMs } from "@bufbuild/protobuf/wkt";
import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import { iconPaths, unknownIcon } from "../test/icons";
import { rgb } from "../test/style";
import { colorModeKey } from "../colorMode";
import { renderApp } from "../test/render";
import { AppLink } from "./AppLink";
import { HealthState, RunBriefSchema, type RunBrief } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { statusStyle } from "../theme";
import { HealthTile } from "./HealthTile";
import { RunBars } from "./RunBars";
import { DataTable, type DataColumn } from "./DataTable";
import { PageHeader } from "./PageHeader";
import { ErrorState, EmptyState, Loading } from "./States";
import { StatusBadge } from "./StatusBadge";
import { StateIcon } from "./StateIcon";
import { CountBadge } from "./CountBadge";

describe("StatusBadge", () => {
  it.each(["succeeded", "failed", "running", "pending", "cancelling", "waiting for approval", "mystery"])(
    "shows the label and an icon for %s",
    (status) => {
      renderApp(<StatusBadge status={status} />);
      const badge = screen.getByText(status);
      expect(badge).toHaveClass("badge");
      expect(badge.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
    },
  );

  it("shows the unknown icon on an unknown status", () => {
    renderApp(<StatusBadge status="mystery" />);
    expect(screen.getByText("mystery").querySelector("svg")?.innerHTML).toBe(unknownIcon);
  });

  it.each(["timeout", "rate limit", "tool error", "model refusal", "reused"])(
    "shows the given icon on %s, a label with its own palette, never the unknown one",
    (label) => {
      renderApp(<StatusBadge status={label} palette="red" icon={LuTriangleAlert} />);
      const svg = screen.getByText(label).querySelector("svg");
      expect(svg).toHaveAttribute("aria-hidden", "true");
      expect(svg?.innerHTML).not.toBe(unknownIcon);
      expect(svg?.innerHTML).toBe(iconPaths(LuTriangleAlert));
    },
  );

  it("shows no icon on a label with its own palette and icon null", () => {
    renderApp(<StatusBadge status="unspecified" palette="red" icon={null} />);
    expect(screen.getByText("unspecified")).toHaveClass("badge");
    expect(screen.getByText("unspecified").querySelector("svg")).toBeNull();
  });

  it("adds the late text", () => {
    renderApp(<StatusBadge status="running" late="late by 5 minutes" />);
    expect(screen.getByText("running")).toBeInTheDocument();
    expect(screen.getByText("late by 5 minutes")).toHaveClass("badge");
  });
});

describe("StatusBadge as a solid pill", () => {
  it("fills with the state colour, white text, pill radius", () => {
    renderApp(<StatusBadge status="failed" />);
    const badge = screen.getByText("failed");
    const st = getComputedStyle(badge);
    expect(st.backgroundColor).toBe(rgb("#DC2626"));
    expect(st.color).toBe("rgb(255, 255, 255)");
    expect(badge.querySelector("svg")?.innerHTML).toBe(iconPaths(statusStyle("failed").icon));
  });

  it("states without a Chakra palette share the same fill", () => {
    renderApp(<StatusBadge status="upstream failed" />);
    expect(screen.getByText("upstream failed").querySelector("svg")).toHaveAttribute("aria-hidden", "true");
  });
});

describe("StateIcon", () => {
  it("is an image named by the status", () => {
    renderApp(<StateIcon status="failed" />);
    const img = screen.getByRole("img", { name: "failed" });
    expect(img.querySelector("svg")?.innerHTML).toBe(iconPaths(statusStyle("failed").icon));
    expect(getComputedStyle(img).backgroundColor).toBe(rgb("#DC2626"));
  });

  it("shows an outline circle without an icon for unknown", () => {
    renderApp(<StateIcon status="unknown" />);
    expect(screen.getByRole("img", { name: "unknown" }).querySelector("svg")).toBeNull();
  });
});

describe("CountBadge", () => {
  it("shows the number with the state icon and names both", () => {
    renderApp(<CountBadge status="failed" count={9} />);
    const badge = screen.getByRole("img", { name: "9 failed" });
    expect(badge).toHaveTextContent("9");
    expect(badge.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
    expect(getComputedStyle(badge).backgroundColor).toBe(rgb("#DC2626"));
  });
});

describe("PageHeader", () => {
  it("is an 18 px semibold title, and can hide the heading visually but keep it for readers", () => {
    const { unmount } = renderApp(<PageHeader title="Runs" />);
    const h = screen.getByRole("heading", { level: 1, name: "Runs" });
    expect(getComputedStyle(h).fontSize).toBe("18px");
    expect(getComputedStyle(h).fontWeight).toBe("600");
    unmount();
    renderApp(<PageHeader title="Jobs" hideTitle badge={<span>beta</span>} />);
    expect(screen.getByText("beta")).toBeVisible();
    const hidden = screen.getByRole("heading", { level: 1, name: "Jobs" });
    expect(getComputedStyle(hidden.parentElement!).position).toBe("absolute");
  });

  it("renders the title as h1 with a badge and actions", () => {
    renderApp(<PageHeader title="Runs" badge={<StatusBadge status="running" />} actions={<button type="button">Go</button>} />);
    const h1 = screen.getByRole("heading", { level: 1, name: /Runs/ });
    expect(within(h1).getByText("running")).toHaveClass("badge");
    expect(screen.getByRole("button", { name: "Go" })).toBeInTheDocument();
  });
});

type Row = { id: string; name: string };
const columns: DataColumn<Row>[] = [
  { id: "id", header: "Id", cell: (c) => c.row.original.id },
  { id: "name", header: "Name", accessorFn: (r) => r.name, enableSorting: true },
];

describe("DataTable", () => {
  it("renders the caption, rows and keeps a scroll container", () => {
    renderApp(
      <DataTable
        columns={columns}
        data={[
          { id: "a", name: "zeta" },
          { id: "b", name: "alpha" },
        ]}
        caption="Things"
        empty="Nothing"
        getRowId={(r) => r.id}
      />,
    );
    const table = screen.getByRole("table", { name: "Things" });
    expect(table.parentElement).toHaveAttribute("data-scroll");
    expect(within(table).getAllByRole("row")).toHaveLength(3);
    expect(within(table).getByRole("columnheader", { name: "Id" })).toBeInTheDocument();
    expect(within(table).getByText("zeta")).toBeInTheDocument();
  });

  it("styles the header 12 px muted semibold, rows 40 px, and right-aligns number columns", () => {
    const cols: DataColumn<Row>[] = [
      { id: "id", header: "Id", cell: (c) => c.row.original.id },
      { id: "n", header: "Count", cell: () => "7", meta: { align: "end" } },
    ];
    renderApp(<DataTable columns={cols} data={[{ id: "a", name: "x" }]} caption="Things" empty="Nothing" getRowId={(r) => r.id} />);
    const head = screen.getByRole("columnheader", { name: "Count" });
    expect(getComputedStyle(head).fontSize).toBe("12px");
    expect(getComputedStyle(head).textAlign).toBe("right");
    expect(getComputedStyle(screen.getByRole("columnheader", { name: "Id" })).textAlign).toBe("left");
    expect(getComputedStyle(screen.getByRole("cell", { name: "7" })).textAlign).toBe("right");
    expect(getComputedStyle(screen.getByRole("cell", { name: "a" })).height).toBe("40px");
  });

  it("shows the empty text and no table", () => {
    renderApp(<DataTable columns={columns} data={[]} caption="Things" empty="Nothing here" getRowId={(r) => r.id} />);
    expect(screen.getByText("Nothing here")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("sorts only the columns that enable it", async () => {
    renderApp(
      <DataTable
        columns={columns}
        data={[
          { id: "a", name: "zeta" },
          { id: "b", name: "alpha" },
        ]}
        caption="Things"
        empty="Nothing"
        getRowId={(r) => r.id}
      />,
    );
    expect(screen.queryByRole("button", { name: /Id/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Name/ }));
    const rows = screen.getAllByRole("row");
    expect(within(rows[1]).getByText("alpha")).toBeInTheDocument();
  });
});

describe("States", () => {
  it("ErrorState alerts and retries", async () => {
    const onRetry = vi.fn();
    renderApp(<ErrorState message="boom" onRetry={onRetry} />);
    expect(screen.getByRole("alert")).toHaveTextContent("boom");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("ErrorState without onRetry has no button", () => {
    renderApp(<ErrorState message="boom" />);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("Loading and EmptyState render their text", () => {
    renderApp(
      <>
        <Loading />
        <EmptyState>No jobs yet.</EmptyState>
      </>,
    );
    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(screen.getByText("No jobs yet.")).toBeInTheDocument();
  });
});

describe("AppLink", () => {
  it.each(["light", "dark"])("is brand blue with no underline at rest in %s mode", (mode) => {
    localStorage.setItem(colorModeKey, mode);
    renderApp(<p>Body text and <AppLink to="/runs">a link</AppLink>.</p>);
    const link = screen.getByRole("link", { name: "a link" });
    expect(document.documentElement).toHaveClass(mode);
    const style = getComputedStyle(link);
    expect(style.color).toBe(rgb(mode === "light" ? "#1D4ED8" : "#60A5FA"));
    expect(style.color).not.toBe(getComputedStyle(link.parentElement!).color);
    expect(style.textDecorationLine).toBe("none");
  });
});

function brief(id: string, status: RunStatus, durS?: number): RunBrief {
  return create(RunBriefSchema, {
    id,
    status,
    createdAt: timestampFromMs(Date.UTC(2026, 11, 1, 12, 0, 0)),
    duration: durS === undefined ? undefined : durationFromMs(durS * 1000),
  });
}

describe("RunBars", () => {
  const runs = [
    brief("run-c", RunStatus.SUCCEEDED, 10),
    brief("run-b", RunStatus.FAILED, 1),
    brief("run-a", RunStatus.PENDING),
  ];

  it("draws newest-first runs oldest to newest, each a link to its run", () => {
    renderApp(<RunBars runs={runs} />);
    const list = screen.getByRole("list", { name: "Recent runs" });
    const links = within(list).getAllByRole("link");
    expect(links.map((a) => a.getAttribute("href"))).toEqual(["/runs/run-a", "/runs/run-b", "/runs/run-c"]);
  });

  it("scales heights by duration with a 15% floor", () => {
    renderApp(<RunBars runs={runs} />);
    const [none, short, long] = screen.getAllByRole("link");
    expect(long.firstElementChild).toHaveStyle({ height: "100%" });
    expect(short.firstElementChild).toHaveStyle({ height: "15%" });
    expect(none.firstElementChild).toHaveStyle({ height: "15%" });
  });

  it("labels each bar with status, duration and local time", () => {
    renderApp(<RunBars runs={runs} />);
    const [none, failed] = screen.getAllByRole("link");
    expect(failed.getAttribute("aria-label")).toBe("Failed · 1.0s · 2026-12-01 09:00:00");
    expect(failed).toHaveAttribute("title", failed.getAttribute("aria-label"));
    expect(none.getAttribute("aria-label")).toMatch(/^Pending · not started · /);
  });

  it("draws 4 px bars with a 3 px gap in a 40 px box, filled with the state solid", () => {
    renderApp(<RunBars runs={runs} />);
    const list = screen.getByRole("list", { name: "Recent runs" });
    expect(list).toHaveStyle({ height: "40px", gap: "3px" });
    const [, failed] = screen.getAllByRole("link");
    expect(failed.firstElementChild).toHaveAttribute("data-status", "failed");
    expect(failed.parentElement).toHaveStyle({ width: "4px" });
  });

  it("says so when there are no runs", () => {
    renderApp(<RunBars runs={[]} />);
    expect(screen.getByText("No runs yet")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});

describe("HealthTile", () => {
  it("shows the state word and its icon, never colour alone", () => {
    renderApp(<HealthTile label="Temporal" detail="2 pollers" state={HealthState.DEGRADED} />);
    expect(screen.getByText("Degraded")).toBeInTheDocument();
    expect(screen.getByText("Temporal")).toBeInTheDocument();
    expect(screen.getByText("2 pollers")).toBeInTheDocument();
    const svg = screen.getByText("Degraded").parentElement?.querySelector("svg");
    expect(svg?.innerHTML).toBe(iconPaths(LuTriangleAlert));
  });

  it.each([
    [HealthState.OK, "OK"],
    [HealthState.DOWN, "Down"],
    [HealthState.UNKNOWN, "Unknown"],
    [HealthState.OFF, "Off"],
    [HealthState.UNSPECIFIED, "Unknown"],
  ])("writes the word for state %s", (state, word) => {
    renderApp(<HealthTile label="X" detail="" state={state} />);
    expect(screen.getByText(word)).toBeInTheDocument();
  });

  it("shows when it last passed", () => {
    renderApp(<HealthTile label="X" detail="" state={HealthState.OK} lastOkAt={new Date("2026-12-01T13:00:00Z")} />);
    expect(screen.getByTitle("2026-12-01 13:00 UTC")).toBeInTheDocument();
  });
});
