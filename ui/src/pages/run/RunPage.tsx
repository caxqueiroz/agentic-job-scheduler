import { Box, Flex, Link } from "@chakra-ui/react";
import { Suspense } from "react";
import { NavLink, Outlet, useLocation, useParams } from "react-router";

import { usePageChrome } from "../../shell/pageChrome";
import { PageHeader } from "../../ui/PageHeader";
import { ErrorState, Loading } from "../../ui/States";
import { RunHeader } from "./RunHeader";
import type { RunContext } from "./runContext";
import { runTabs } from "./tabs";
import { TaskPanel } from "./TaskPanel";
import { useRun } from "./useRun";

// RunPage is the shell of /runs/:id/<view>: crumbs, the run's header, the tab
// bar, the view in the Outlet (which reads the run with useRunContext), and
// the task panel, open while ?task is set. The query string (?task, &attempt)
// is kept when moving between views.
export function RunPage() {
  const id = useParams().id ?? "";
  const { search } = useLocation();
  const data = useRun(id);
  const { run } = data;
  usePageChrome({
    crumbs: run
      ? [
          { label: "Job", value: run.jobName, to: `/jobs/${encodeURIComponent(run.jobName)}` },
          { label: "Run", value: id.slice(0, 8), to: `/runs/${encodeURIComponent(id)}` },
        ]
      : [{ label: "Run", value: id.slice(0, 8) }],
  });

  if (!run) {
    return (
      <>
        <PageHeader title="Run" />
        {data.error && <ErrorState message={data.error} />}
        {data.loading && <Loading />}
      </>
    );
  }

  const context: RunContext = { ...data, run };
  const base = `/runs/${encodeURIComponent(id)}`;
  return (
    <>
      <RunHeader run={run} approvals={data.approvals} eventWaits={data.eventWaits} reload={data.reload} />
      {data.error && <ErrorState message={data.error} />}
      <Box as="nav" aria-label="Run pages" overflowX="auto" borderBottomWidth="1px" mb="4">
        <Flex gap="1" minW="max-content">
          {runTabs.map((t) => (
            <Link
              key={t.path}
              asChild
              px="3"
              py="2"
              whiteSpace="nowrap"
              textDecoration="none"
              color="fg.muted"
              borderBottomWidth="2px"
              borderColor="transparent"
              mb="-1px"
              _hover={{ color: "fg" }}
              css={{ "&[aria-current=page]": { color: "var(--chakra-colors-fg)", fontWeight: "semibold", borderColor: "currentColor" } }}
            >
              <NavLink to={`${base}/${t.path}${search}`}>{t.label}</NavLink>
            </Link>
          ))}
        </Flex>
      </Box>
      {/* Its own boundary: a view chunk loading must not blank the shell. */}
      <Suspense fallback={<Loading />}>
        <Outlet context={context} />
      </Suspense>
      <TaskPanel runId={id} />
    </>
  );
}
