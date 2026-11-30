import { Box, Button, Flex, IconButton, Link, Menu, Portal } from "@chakra-ui/react";
import { Suspense } from "react";
import type { IconType } from "react-icons";
import { LuCheck, LuChevronDown, LuNetwork, LuTableProperties } from "react-icons/lu";
import { NavLink, Outlet, useParams, useSearchParams } from "react-router";

import { lazyPage } from "../../chunkReload";
import { usePageChrome } from "../../shell/pageChrome";
import { TwoPane } from "../../ui/TwoPane";
import { ErrorState, Loading } from "../../ui/States";
import { useSearchState } from "../../useSearchState";
import { GridTab } from "./GridTab";
import { defaultRuns, runCounts } from "./gridPoll";
import { JobHeader } from "./JobHeader";
import { jobTabs } from "./tabs";
import { TriggerButton } from "./TriggerButton";
import { useJobVersion } from "./useJobVersion";

// The graph pulls in React Flow: it loads only when the Graph pane is chosen.
const GraphTab = lazyPage(() => import("./GraphTab").then((m) => m.GraphTab));

type Pane = "grid" | "graph";

// Options is the menu of the left pane's toolbar: how many runs the grid shows.
function Options({ runs, onChange }: { runs: number; onChange: (n: number) => void }) {
  return (
    <Menu.Root onSelect={(d) => onChange(Number(d.value))}>
      <Menu.Trigger asChild>
        <Button size="xs" variant="outline" ms="auto">
          Options <LuChevronDown aria-hidden />
        </Button>
      </Menu.Trigger>
      <Portal>
        <Menu.Positioner>
          <Menu.Content minW="40">
            <Menu.ItemGroup>
              <Menu.ItemGroupLabel>Number of runs</Menu.ItemGroupLabel>
              {runCounts.map((n) => (
                <Menu.Item key={n} value={String(n)}>
                  {n} runs
                  {n === runs && <LuCheck aria-label="current" />}
                </Menu.Item>
              ))}
            </Menu.ItemGroup>
          </Menu.Content>
        </Menu.Positioner>
      </Portal>
    </Menu.Root>
  );
}

// LeftPane is the toolbar (Grid | Graph, Options) and the view it picks.
function LeftPane() {
  const [f, set] = useSearchState({ pane: "grid", runs: String(defaultRuns) });
  const pane: Pane = f.pane === "graph" ? "graph" : "grid";
  const runs = runCounts.includes(Number(f.runs)) ? Number(f.runs) : defaultRuns;
  const toggle = (value: Pane, label: string, Glyph: IconType) => (
    <IconButton
      size="xs"
      variant={pane === value ? "solid" : "outline"}
      colorPalette={pane === value ? "blue" : undefined}
      aria-label={label}
      title={label}
      aria-pressed={pane === value}
      onClick={() => set({ pane: value })}
    >
      <Glyph aria-hidden />
    </IconButton>
  );
  return (
    <>
      <Flex role="toolbar" aria-label="Grid or graph" align="center" gap="1" mb="2">
        {toggle("grid", "Grid", LuTableProperties)}
        {toggle("graph", "Graph", LuNetwork)}
        <Options runs={runs} onChange={(n) => set({ runs: String(n) })} />
      </Flex>
      {pane === "grid" ? (
        <GridTab />
      ) : (
        <Suspense fallback={<Loading />}>
          <GraphTab />
        </Suspense>
      )}
    </>
  );
}

// JobPage is /jobs/:name/<tab> as Airflow's Dag page: the runs grid or the
// graph on the left, the job's header card, tabs and the tab on the right. The
// selected version (?version=N) and the left pane's state (?pane=, ?runs=) are
// kept when moving between tabs.
export function JobPage() {
  const name = useParams().name ?? "";
  const { version, spec, selected, error } = useJobVersion(name);
  const [params] = useSearchParams();
  const [f] = useSearchState({ pane: "grid" });
  const keep = new URLSearchParams();
  for (const key of ["version", "pane", "runs"]) {
    const v = params.get(key);
    if (v) keep.set(key, v);
  }
  const query = keep.toString();
  const search = query ? `?${query}` : "";
  const base = `/jobs/${encodeURIComponent(name)}`;
  usePageChrome({
    crumbs: [{ label: "Job", value: name, to: base }],
    actions: <TriggerButton name={name} />,
  });
  return (
    <TwoPane
      storageKey="job-page-left"
      leftLabel={f.pane === "graph" ? "Job graph" : "Runs grid"}
      rightLabel="Job details"
      left={<LeftPane />}
      right={
        <>
          <JobHeader name={name} description={spec?.description} version={version?.version ?? selected} />
          {error && <ErrorState message={error} />}
          <Box as="nav" aria-label="Job pages" overflowX="auto" borderBottomWidth="1px" mb="4">
            <Flex gap="1" minW="max-content">
              {jobTabs.map((t) => (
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
          {/* Its own boundary: a tab chunk loading must not blank the shell. */}
          <Suspense fallback={<Loading />}>
            <Outlet />
          </Suspense>
        </>
      }
    />
  );
}
