import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Box, Button, Flex, Grid, Heading, HStack, SegmentGroup, Text } from "@chakra-ui/react";
import { useMemo } from "react";
import { LuCalendarDays, LuChevronLeft, LuChevronRight, LuCircleCheck, LuTriangleAlert } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { usePageChrome } from "../shell/pageChrome";
import { localDayKey, relativeTime, utcTitle, zoneTime } from "../time";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { useSearchState } from "../useSearchState";
import { useClients } from "../useSession";
import { useScheduledJobs } from "./calendar/useCalendarJobs";
import { PausedBadge, ScheduleCalendar, ScheduleTimeline, TimelineLegend } from "./ScheduleCalendarView";
import {
  addDays,
  hhmm,
  holidaysByDay,
  jobHue,
  parseKey,
  placeRuns,
  spanDays,
  timelineRows,
  timelineSpan,
  weekDays,
  windowFor,
  type View,
} from "./scheduleCalendar";

const defaults = { view: "timeline", date: "" };
const views: { value: View; label: string }[] = [
  { value: "timeline", label: "Timeline" },
  { value: "week", label: "Week" },
  { value: "month", label: "Month" },
];
const nextShown = 3;

const monthTitle = new Intl.DateTimeFormat("en-US", { month: "long", year: "numeric" });
const shortDay = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric" });
const fullDay = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric" });
const runDay = new Intl.DateTimeFormat("en-US", { weekday: "short", month: "short", day: "numeric" });

function spanTitle(keys: string[]): string {
  const [first, last] = [parseKey(keys[0]) as Date, parseKey(keys[keys.length - 1]) as Date];
  return first.getFullYear() === last.getFullYear()
    ? `${shortDay.format(first)} – ${fullDay.format(last)}`
    : `${fullDay.format(first)} – ${fullDay.format(last)}`;
}

function rangeTitle(view: View, anchorKey: string): string {
  if (view === "month") {
    return monthTitle.format(parseKey(anchorKey) ?? new Date());
  }
  return spanTitle(view === "week" ? weekDays(anchorKey) : spanDays(anchorKey, timelineSpan));
}

const units: Record<View, string> = { timeline: "2 weeks", week: "week", month: "month" };

function moved(view: View, anchorKey: string, dir: -1 | 1): Date {
  const anchor = parseKey(anchorKey) as Date;
  switch (view) {
    case "month":
      return new Date(anchor.getFullYear(), anchor.getMonth() + dir, 1);
    case "week":
      return addDays(parseKey(weekDays(anchorKey)[0]) as Date, 7 * dir);
    default:
      return addDays(anchor, timelineSpan * dir);
  }
}

export function SchedulesPage() {
  const { insights } = useClients();
  const [f, set] = useSearchState(defaults);
  const view: View = f.view === "week" || f.view === "month" ? f.view : "timeline";
  const todayKey = localDayKey(new Date());
  const anchorKey = parseKey(f.date) ? f.date : todayKey;
  usePageChrome({ crumbs: [{ value: "Schedules" }] });

  // One call per view and window; the plan is in the future, so no polling.
  const q = useQuery(`schedules:${view}:${anchorKey}`, () => {
    const w = windowFor(view, anchorKey);
    return insights.listSchedules({ from: timestampFromDate(w.from), to: timestampFromDate(w.to) });
  });
  // The cards' next runs come from now on, whatever window is in view.
  const upcoming = useScheduledJobs();

  const scheduled = q.data?.schedules;
  const runs = useMemo(() => placeRuns(scheduled ?? []), [scheduled]);
  const holidays = useMemo(() => holidaysByDay(scheduled ?? []), [scheduled]);
  const rows = useMemo(() => timelineRows(scheduled ?? []), [scheduled]);
  const unit = units[view];

  return (
    <>
      <PageHeader title="Schedules" />
      <Flex gap="3" align="center" wrap="wrap" mb="3">
        <HStack gap="1">
          <Button variant="outline" size="sm" px="2" aria-label={`Previous ${unit}`} onClick={() => set({ date: localDayKey(moved(view, anchorKey, -1)) })}>
            <LuChevronLeft />
          </Button>
          <Button variant="outline" size="sm" onClick={() => set({ date: "" })}>
            Today
          </Button>
          <Button variant="outline" size="sm" px="2" aria-label={`Next ${unit}`} onClick={() => set({ date: localDayKey(moved(view, anchorKey, 1)) })}>
            <LuChevronRight />
          </Button>
        </HStack>
        <Heading as="h2" fontSize="18px" fontWeight="semibold" flex="1" minW="0">
          {rangeTitle(view, anchorKey)}
        </Heading>
        <SegmentGroup.Root size="sm" value={view} onValueChange={(e) => set({ view: e.value ?? "timeline" })}>
          <SegmentGroup.Indicator />
          <SegmentGroup.Items items={views} />
        </SegmentGroup.Root>
      </Flex>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data &&
        (view === "timeline" ? (
          <>
            <ScheduleTimeline rows={rows} days={spanDays(anchorKey, timelineSpan)} todayKey={todayKey} />
            <TimelineLegend />
          </>
        ) : (
          <ScheduleCalendar view={view} anchorKey={anchorKey} todayKey={todayKey} runs={runs} holidays={holidays} />
        ))}
      <Box as="section" mt="6" minW="0">
        <Heading as="h2" fontSize="15px" fontWeight="semibold" mb="2">
          All schedules
        </Heading>
        {upcoming.error && <ErrorState message={upcoming.error} onRetry={upcoming.reload} />}
        {upcoming.loading && !upcoming.data && <Loading />}
        {upcoming.data &&
          (upcoming.data.length === 0 ? (
            <Text color="fg.muted">No schedules yet.</Text>
          ) : (
            <Grid templateColumns="repeat(auto-fill, minmax(300px, 1fr))" gap="3">
              {[...upcoming.data]
                .sort((a, b) => (a.schedule?.jobName ?? "").localeCompare(b.schedule?.jobName ?? ""))
                .map((s) => (
                  <ScheduleCard key={s.schedule?.jobName} s={s} />
                ))}
            </Grid>
          ))}
      </Box>
    </>
  );
}

// nextRuns is the next n run times from now: the schedule's next run, then the
// window's runs after it, without repeats.
function nextRuns(s: ScheduledJob, now: Date, n: number): Date[] {
  if (s.schedule?.paused) {
    return [];
  }
  const all = [...(s.schedule?.nextRunTimes ?? []), ...s.runTimes].map(timestampDate).filter((t) => t.getTime() >= now.getTime());
  const seen = new Set<number>();
  return all
    .sort((a, b) => a.getTime() - b.getTime())
    .filter((t) => !seen.has(t.getTime()) && seen.add(t.getTime()))
    .slice(0, n);
}

function Label({ children, note }: { children: string; note?: string }) {
  return (
    <Text fontSize="12px" fontWeight="semibold" color="fg.muted" mb="1">
      {children}
      {note && (
        <>
          {" · "}
          <Text as="span" fontWeight="normal">
            {note}
          </Text>
        </>
      )}
    </Text>
  );
}

function ScheduleCard({ s }: { s: ScheduledJob }) {
  const sc = s.schedule;
  if (!sc) {
    return null;
  }
  const now = new Date();
  const next = nextRuns(s, now, nextShown);
  return (
    <Box as="article" aria-label={sc.jobName} bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" p="3" minW="0" colorPalette={jobHue(sc.jobName)}>
      <Flex data-card-header align="center" gap="2" minW="0" mb="1">
        <Box w="10px" h="10px" rounded="full" bg={sc.paused ? "fg.subtle" : "colorPalette.solid"} flexShrink={0} aria-hidden="true" />
        <Box flex="1" minW="0" fontSize="14px" fontWeight="semibold" truncate title={sc.jobName}>
          <Box asChild color="link" textDecoration="none" _hover={{ textDecoration: "underline" }}>
            <RouterLink to={`/jobs/${encodeURIComponent(sc.jobName)}`}>{sc.jobName}</RouterLink>
          </Box>
        </Box>
        {sc.paused ? (
          <PausedBadge />
        ) : (
          <Flex as="span" align="center" gap="1" rounded="full" px="2" fontSize="12px" lineHeight="20px" bg="green.subtle" color="green.fg" flexShrink={0}>
            <LuCircleCheck aria-hidden="true" size={12} />
            Active
          </Flex>
        )}
      </Flex>
      <Text fontSize="13px" color="fg.muted" mb="2">
        {sc.description}
      </Text>
      {sc.paused && sc.pauseNote && (
        <Text fontSize="13px" fontStyle="italic" color="fg.muted" mb="2" lineClamp={2} overflowWrap="anywhere" title={sc.pauseNote}>
          {sc.pauseNote}
        </Text>
      )}
      {(sc.calendar || sc.coverageWarning) && (
        <Flex gap="2" wrap="wrap" align="center" mb="2" fontSize="12px">
          {sc.calendar && (
            <Flex as="span" align="center" gap="1" bg="bg.muted" rounded="full" px="2" lineHeight="20px" title={`Calendar ${sc.calendar}`}>
              <LuCalendarDays aria-hidden="true" size={12} />
              <span>{sc.calendar}</span>
            </Flex>
          )}
          {sc.coverageWarning && (
            <Flex align="flex-start" gap="1" color="orange.fg" title={sc.coverageWarning} minW="0">
              <Box as="span" mt="3px" flexShrink={0}>
                <LuTriangleAlert aria-hidden="true" size={12} />
              </Box>
              <Text as="span">{sc.coverageWarning}</Text>
            </Flex>
          )}
        </Flex>
      )}
      {!sc.paused && (
        <>
          {/* The rule above is in the job's zone; these are the viewer's. */}
          <Label note="your time">Next runs</Label>
          {next.length === 0 ? (
            <Text fontSize="13px" color="fg.muted">
              No upcoming runs
            </Text>
          ) : (
            <Box as="ul" aria-label="Next runs" m="0" p="0" fontSize="13px">
              {next.map((t, i) => (
                <Flex as="li" key={t.getTime()} listStyleType="none" gap="2" align="baseline" title={`${utcTitle(t)} · ${zoneTime(t, sc.timezone)}`}>
                  <Text as="span" fontVariantNumeric="tabular-nums">{`${runDay.format(t)} · ${hhmm(t)}`}</Text>
                  {i === 0 && (
                    <Text as="span" fontSize="12px" color="fg.muted">
                      {relativeTime(t, now)}
                    </Text>
                  )}
                </Flex>
              ))}
            </Box>
          )}
        </>
      )}
    </Box>
  );
}
