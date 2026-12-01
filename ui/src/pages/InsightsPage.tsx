import { Flex, Input, NativeSelect, Stack, Text } from "@chakra-ui/react";

import type { Clients } from "../api";
import { usePageChrome } from "../shell/pageChrome";
import { localDayKey } from "../time";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState } from "../ui/States";
import { useQuery } from "../useQuery";
import { useClients } from "../useSession";
import { FailurePatterns } from "./insights/FailurePatterns";
import { insightsRanges, lastDay, useInsightsParams, type InsightsRangeKey } from "./insights/params";
import { Leaderboards } from "./insights/Leaderboards";
import { Trends } from "./insights/Trends";

const jobPageSize = 500;

// jobNames is every job's name, by name, for the job filter.
async function jobNames(insights: Clients["insights"]): Promise<string[]> {
  const names: string[] = [];
  let token = "";
  do {
    const r = await insights.listJobSummaries({ recentRuns: 1, pageSize: jobPageSize, pageToken: token });
    names.push(...r.jobs.map((j) => j.name));
    token = r.nextPageToken;
  } while (token !== "");
  return names;
}

// InsightsPage shows patterns across runs: trends, failure patterns and
// leaderboards over a range, for every job or one. The range and the job
// live in the URL; every chart opens the runs behind it.
export function InsightsPage() {
  usePageChrome({ crumbs: [{ value: "Insights" }] });
  // The sections below take params.range and params.job.
  const params = useInsightsParams();
  return (
    <>
      <PageHeader title="Insights" actions={<Controls />}>
        {!params.error && (
          <Text fontSize="12px" color="fg.muted" fontVariantNumeric="tabular-nums">
            {`${localDayKey(params.range.from)} – ${lastDay(params.range)}`}
          </Text>
        )}
      </PageHeader>
      {params.error ? (
        <ErrorState message={params.error} />
      ) : (
        <Stack gap="4">
          <Trends />
          <FailurePatterns range={params.range} job={params.job} />
          <Leaderboards range={params.range} job={params.job} />
        </Stack>
      )}
    </>
  );
}

// Controls are the range picker (with from and to for a custom range) and
// the job filter. A failed job listing leaves the filter with All jobs and
// the URL's job.
function Controls() {
  const { range, job, error, custom, setRange, setJob } = useInsightsParams();
  // Only a custom range can be in error; it stays chosen while it is fixed.
  const selected: InsightsRangeKey = error ? "custom" : range.key;
  const { insights } = useClients();
  const jobs = useQuery("insights:jobs", () => jobNames(insights));
  const names = jobs.data ?? [];
  const options = job && !names.includes(job) ? [job, ...names] : names;
  const pick = (key: InsightsRangeKey) => {
    // Custom starts from the window on screen.
    if (key === "custom") setRange(key, { from: localDayKey(range.from), to: lastDay(range) });
    else setRange(key);
  };
  return (
    <Flex align="center" gap="2" wrap="wrap">
      <NativeSelect.Root size="xs" w="auto">
        <NativeSelect.Field aria-label="Range" value={selected} onChange={(e) => pick(e.target.value as InsightsRangeKey)} fontSize="12px">
          {insightsRanges.map((r) => (
            <option key={r.key} value={r.key}>
              {r.label}
            </option>
          ))}
        </NativeSelect.Field>
        <NativeSelect.Indicator />
      </NativeSelect.Root>
      {selected === "custom" && (
        <>
          <Input type="date" size="xs" w="auto" fontSize="12px" aria-label="From" value={custom.from} onChange={(e) => setRange("custom", { from: e.target.value, to: custom.to })} />
          <Input type="date" size="xs" w="auto" fontSize="12px" aria-label="To" value={custom.to} onChange={(e) => setRange("custom", { from: custom.from, to: e.target.value })} />
        </>
      )}
      <NativeSelect.Root size="xs" w="auto">
        <NativeSelect.Field aria-label="Job" value={job} onChange={(e) => setJob(e.target.value)} fontSize="12px">
          <option value="">All jobs</option>
          {options.map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </NativeSelect.Field>
        <NativeSelect.Indicator />
      </NativeSelect.Root>
    </Flex>
  );
}
