import { Box, Flex, Link, Text } from "@chakra-ui/react";
import { Suspense, useCallback, useMemo } from "react";
import { Link as RouterLink, Navigate, Outlet, useLocation, useParams } from "react-router";

import { graphOf, parseSpec } from "../../spec";
import { usePageChrome } from "../../shell/pageChrome";
import { stampOf } from "../../time";
import { PageHeader } from "../../ui/PageHeader";
import { ErrorState, Loading } from "../../ui/States";
import { TwoPane } from "../../ui/TwoPane";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import type { RunContext } from "./runContext";
import { RunGanttView } from "./RunGanttView";
import { RunGraphView } from "./RunGraphView";
import { RunGridView } from "./RunGridView";
import { useRun } from "./useRun";

// The left pane's views, in toggle order; graph is the default, as in
// Airflow's run view.
const panes = [
  { id: "graph", label: "Graph" },
  { id: "grid", label: "Grid" },
  { id: "gantt", label: "Gantt" },
] as const;
type Pane = (typeof panes)[number]["id"];

function paneOf(v: string | null): Pane {
  return panes.find((p) => p.id === v)?.id ?? "graph";
}

// Parameters that belong to one view: the attempt to a task, the tab to the
// run or task pane, and ?task to the earlier panel links.
const viewParams = ["attempt", "tab", "task"];

// RunPage is /runs/:id and /runs/:id/tasks/:taskId: Airflow's Dag Run view.
// The left pane shows the run as a graph, grid or Gantt (?pane); the right
// pane is the run's details or, with a task in the URL, the task view (the
// Outlet). It reads the run and its version's spec once, for both panes, so
// opening a task reads nothing again.
export function RunPage() {
  const { id = "", taskId } = useParams();
  const { search, pathname } = useLocation();
  const { jobs } = useClients();
  const data = useRun(id);
  const { run } = data;
  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const spec = useMemo(() => parseSpec(version.data?.version?.spec), [version.data]);
  const graph = useMemo(() => (spec ? graphOf(spec) : null), [spec]);

  const base = `/runs/${encodeURIComponent(id)}`;
  const params = new URLSearchParams(search);
  const pane = paneOf(params.get("pane"));
  const kept = new URLSearchParams(search);
  for (const k of viewParams) kept.delete(k);
  const keptText = kept.toString();
  const taskHref = useCallback(
    (row: string, attempt = 0) => {
      const q = new URLSearchParams(keptText);
      if (attempt > 0) q.set("attempt", String(attempt));
      const s = q.toString();
      return `${base}/tasks/${encodeURIComponent(row)}${s ? `?${s}` : ""}`;
    },
    [base, keptText],
  );
  const runHref = `${base}${keptText ? `?${keptText}` : ""}`;

  usePageChrome({
    crumbs: [
      ...(run ? [{ label: "Job", value: run.jobName, to: `/jobs/${encodeURIComponent(run.jobName)}` }] : []),
      { label: "Run", value: run ? stampOf(run.startedAt ?? run.createdAt) : id.slice(0, 8), to: runHref },
      ...(taskId ? [{ label: "Task", value: taskId }] : []),
    ],
  });

  // The earlier task panel was ?task=<row>&attempt=<n>: open the task view.
  const oldTask = params.get("task");
  if (!taskId && oldTask) {
    const q = new URLSearchParams(search);
    q.delete("task");
    const s = q.toString();
    return <Navigate to={`${base}/tasks/${encodeURIComponent(oldTask)}${s ? `?${s}` : ""}`} replace />;
  }

  if (!run) {
    return (
      <>
        <PageHeader title="Run" />
        {data.error && <ErrorState message={data.error} />}
        {data.loading && <Loading />}
      </>
    );
  }

  const ctx: RunContext = { ...data, run, spec, graph, specLoading: version.loading, taskHref, runHref };
  const paneHref = (p: Pane) => {
    const q = new URLSearchParams(search);
    q.set("pane", p);
    return `${pathname}?${q.toString()}`;
  };
  const left = (
    <>
      <Flex role="group" aria-label="Left pane view" gap="0" mb="3" borderWidth="1px" borderColor="card.border" rounded="md" w="fit-content" overflow="hidden">
        {panes.map((p) => (
          <Link
            key={p.id}
            asChild
            px="3"
            py="1"
            fontSize="13px"
            textDecoration="none"
            color="fg.muted"
            _hover={{ bg: "brand.tint" }}
            css={{ "&[aria-current=page]": { background: "var(--chakra-colors-brand-solid)", color: "white", fontWeight: 600 } }}
          >
            <RouterLink to={paneHref(p.id)} aria-current={p.id === pane ? "page" : undefined} replace>
              {p.label}
            </RouterLink>
          </Link>
        ))}
      </Flex>
      <Box minW="0">
        {pane === "graph" && <RunGraphView ctx={ctx} />}
        {pane === "grid" && <RunGridView ctx={ctx} />}
        {pane === "gantt" && <RunGanttView ctx={ctx} />}
      </Box>
    </>
  );
  const right = (
    <>
      {data.error && <ErrorState message={data.error} />}
      {/* Its own boundary: a pane chunk loading must not blank the page. */}
      <Suspense fallback={<Loading />}>
        <Outlet context={ctx} />
      </Suspense>
    </>
  );
  return (
    <TwoPane
      left={left}
      right={right}
      storageKey="ajs.runPage.leftPct"
      leftLabel="Run tasks"
      rightLabel={taskId ? "Task details" : "Run details"}
    />
  );
}

// RunViewRedirect sends the earlier /runs/:id/<view> URLs to the run page:
// grid, graph and gantt pick the left pane and details the Details tab. The
// rest of the query (an earlier ?task, too) is kept. Any other view is not
// a page.
export function RunViewRedirect() {
  const { id = "", view = "" } = useParams();
  const { search, hash } = useLocation();
  const q = new URLSearchParams();
  if (view === "details") q.set("tab", "details");
  else if (panes.some((p) => p.id === view)) q.set("pane", view);
  else return <Text>Page not found.</Text>;
  for (const [k, v] of new URLSearchParams(search)) q.append(k, v);
  return <Navigate to={{ pathname: `/runs/${encodeURIComponent(id)}`, search: `?${q.toString()}`, hash }} replace />;
}
