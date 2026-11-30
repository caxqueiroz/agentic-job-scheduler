import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Badge, Button, Flex, Heading, HStack, SegmentGroup, Text } from "@chakra-ui/react";
import { useMemo } from "react";
import { LuTriangleAlert } from "react-icons/lu";

import { none } from "../format";
import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { localDayKey, relativeTime, utcTitle } from "../time";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { PageHeader } from "../ui/PageHeader";
import { Section } from "../ui/Section";
import { ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { useSearchState } from "../useSearchState";
import { useClients } from "../useSession";
import { ScheduleCalendar } from "./ScheduleCalendarView";
import { addDays, holidaysByDay, parseKey, placeRuns, weekDays, windowFor } from "./scheduleCalendar";

const defaults = { view: "month", date: "" };
type View = "week" | "month";

const monthTitle = new Intl.DateTimeFormat("en-US", { month: "long", year: "numeric" });
const shortDay = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric" });
const fullDay = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric" });

function rangeTitle(view: View, anchorKey: string): string {
  const a = parseKey(anchorKey) ?? new Date();
  if (view === "month") {
    return monthTitle.format(a);
  }
  const days = weekDays(anchorKey).map((k) => parseKey(k) as Date);
  const [first, last] = [days[0], days[6]];
  return first.getFullYear() === last.getFullYear()
    ? `${shortDay.format(first)} – ${fullDay.format(last)}`
    : `${fullDay.format(first)} – ${fullDay.format(last)}`;
}

export function SchedulesPage() {
  const { insights } = useClients();
  const [f, set] = useSearchState(defaults);
  const view: View = f.view === "week" ? "week" : "month";
  const anchorKey = parseKey(f.date) ? f.date : localDayKey(new Date());

  // One call per view and window; the plan is in the future, so no polling.
  const q = useQuery(`schedules:${view}:${anchorKey}`, () => {
    const w = windowFor(view, anchorKey);
    return insights.listSchedules({ from: timestampFromDate(w.from), to: timestampFromDate(w.to) });
  });

  const scheduled = q.data?.schedules;
  const runs = useMemo(() => placeRuns(scheduled ?? []), [scheduled]);
  const holidays = useMemo(() => holidaysByDay(scheduled ?? []), [scheduled]);

  const anchor = parseKey(anchorKey) as Date;
  const move = (dir: -1 | 1) => {
    const next =
      view === "month" ? new Date(anchor.getFullYear(), anchor.getMonth() + dir, 1) : addDays(parseKey(weekDays(anchorKey)[0]) as Date, 7 * dir);
    set({ date: localDayKey(next) });
  };
  const unit = view === "month" ? "month" : "week";

  return (
    <>
      <PageHeader title="Schedules" />
      <Flex gap="3" align="center" wrap="wrap" mb="4">
        <SegmentGroup.Root value={view} onValueChange={(e) => set({ view: e.value ?? "month" })}>
          <SegmentGroup.Indicator />
          <SegmentGroup.Items
            items={[
              { value: "week", label: "Week" },
              { value: "month", label: "Month" },
            ]}
          />
        </SegmentGroup.Root>
        <HStack gap="1">
          <Button variant="outline" size="sm" aria-label={`Previous ${unit}`} onClick={() => move(-1)}>
            ‹
          </Button>
          <Button variant="outline" size="sm" onClick={() => set({ date: "" })}>
            Today
          </Button>
          <Button variant="outline" size="sm" aria-label={`Next ${unit}`} onClick={() => move(1)}>
            ›
          </Button>
        </HStack>
        <Heading as="h2" size="lg">
          {rangeTitle(view, anchorKey)}
        </Heading>
      </Flex>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data && <ScheduleCalendar view={view} anchorKey={anchorKey} runs={runs} holidays={holidays} />}
      {q.data && (
        <Section title="All schedules">
          <DataTable columns={columns} data={q.data.schedules} caption="All schedules" empty="No schedules yet." getRowId={(s) => s.schedule?.jobName ?? ""} />
        </Section>
      )}
    </>
  );
}

const columns: DataColumn<ScheduledJob>[] = [
  {
    id: "job",
    header: "Job",
    cell: ({ row }) => {
      const name = row.original.schedule?.jobName ?? "";
      return <AppLink to={`/jobs/${encodeURIComponent(name)}`}>{name}</AppLink>;
    },
  },
  { id: "rule", header: "Rule", cell: ({ row }) => row.original.schedule?.description ?? none },
  {
    id: "next",
    header: "Next run",
    cell: ({ row }) => {
      const first = row.original.schedule?.nextRunTimes[0];
      if (!first || row.original.schedule?.paused) {
        return none;
      }
      const at = timestampDate(first);
      return <span title={utcTitle(at)}>{relativeTime(at, new Date())}</span>;
    },
  },
  { id: "calendar", header: "Calendar", cell: ({ row }) => row.original.schedule?.calendar || none },
  {
    id: "state",
    header: "State",
    cell: ({ row }) => {
      const s = row.original.schedule;
      if (!s) {
        return none;
      }
      return (
        <Flex gap="2" align="center" wrap="wrap">
          {s.paused ? (
            <Text as="span">{s.pauseNote ? `Paused: ${s.pauseNote}` : "Paused"}</Text>
          ) : (
            <Badge>Active</Badge>
          )}
          {s.coverageWarning && (
            <span title={s.coverageWarning} role="img" aria-label={s.coverageWarning}>
              <LuTriangleAlert />
            </span>
          )}
        </Flex>
      );
    },
  },
];
