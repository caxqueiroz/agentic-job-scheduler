import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Alert, Box, Button, Flex, Grid, Heading, IconButton, NativeSelect, Tabs, Text } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";
import { LuCalendarClock, LuCalendarDays, LuChevronLeft, LuChevronRight, LuPencil } from "react-icons/lu";
import { useNavigate, useParams } from "react-router";

import { hasScope } from "../api";
import { daysUntil, formatCivilDate } from "../civilDate";
import { formatTime, none } from "../format";
import type { Calendar, Holiday } from "../gen/ajs/v1/calendar_pb";
import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { usePageChrome } from "../shell/pageChrome";
import { relativeTime, utcTitle } from "../time";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { useClients, useSession } from "../useSession";
import { weekendText } from "./calendarText";
import { DeleteCalendarDialog, EditWeekendDialog } from "./calendar/CalendarDialogs";
import { coverageOf, warnDays } from "./calendar/calendarCoverage";
import { CoveragePill } from "./calendar/CoveragePill";
import { weekdayOf } from "./calendar/dates";
import { HolidayEditor } from "./calendar/HolidayEditor";
import { SectionLabel, UpcomingHolidays } from "./calendar/UpcomingHolidays";
import { jobsUsing, useScheduledJobs } from "./calendar/useCalendarJobs";
import { businessDays } from "./calendar/yearGrid";
import { HeatmapLegend, YearHeatmap } from "./calendar/YearHeatmap";

const holidayColumns: DataColumn<Holiday>[] = [
  { id: "date", header: "Date", cell: ({ row }) => formatCivilDate(row.original.date) },
  { id: "weekday", header: "Weekday", cell: ({ row }) => weekdayOf(row.original.date) },
  { id: "name", header: "Name", cell: ({ row }) => row.original.name },
];

function coverageBanner(through: string, today: Date): string | null {
  if (!through) {
    return "No holidays have been entered. Runs on this calendar skip weekends only.";
  }
  if (daysUntil(through, today) < warnDays) {
    return `Holidays are entered only through ${formatCivilDate(through)}. Runs after that ignore holidays.`;
  }
  return null;
}

function jobColumns(now: Date): DataColumn<ScheduledJob>[] {
  return [
    {
      id: "job",
      header: "Job",
      cell: ({ row: { original: s } }) => (
        <AppLink to={`/jobs/${encodeURIComponent(s.schedule?.jobName ?? "")}`}>{s.schedule?.jobName}</AppLink>
      ),
    },
    { id: "schedule", header: "Schedule", cell: ({ row: { original: s } }) => s.schedule?.description || none },
    {
      id: "next",
      header: "Next run",
      // A relative time ("in 2 days"): numeric, so right-aligned.
      meta: { align: "end" },
      cell: ({ row: { original: s } }) => {
        if (s.schedule?.paused) return "paused";
        const next = s.schedule?.nextRunTimes[0] ?? s.runTimes[0];
        if (!next) return none;
        const at = timestampDate(next);
        return <span title={utcTitle(at)}>{relativeTime(at, now)}</span>;
      },
    },
  ];
}

function When({ label, t }: { label: string; t: Calendar["createdAt"] }) {
  if (!t) return null;
  return <span title={utcTitle(timestampDate(t))}>{`${label} ${formatTime(t)}`}</span>;
}

// Kpi is one number of the header card: a 12 px muted label over the value.
function Kpi({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Box role="group" aria-label={label} minW="0" px={{ base: "0", md: "5" }} borderLeftWidth={{ base: "0", md: "1px" }} borderColor="card.border" _first={{ pl: "0", borderLeftWidth: "0" }}>
      <Text fontSize="12px" color="fg.muted" mb="0.5" whiteSpace="nowrap">
        {label}
      </Text>
      <Box fontSize="20px" fontWeight="semibold" lineHeight="28px" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap">
        {children}
      </Box>
    </Box>
  );
}

const card = { bg: "card.bg", borderWidth: "1px", borderColor: "card.border", rounded: "md", p: "3", minW: "0" } as const;

type Tab = "holidays" | "jobs" | "coverage";

export function CalendarPage() {
  const name = useParams().name ?? "";
  const { calendars } = useClients();
  const { session } = useSession();
  const admin = hasScope(session?.scopes ?? [], Scope.ADMIN);
  const navigate = useNavigate();
  const now = new Date();
  const [year, setYear] = useState(() => new Date().getFullYear());
  const [editing, setEditing] = useState(false);
  const [tab, setTab] = useState<Tab>("holidays");
  const [dialog, setDialog] = useState<"weekend" | "delete" | null>(null);
  // Every year's holidays: the heatmap, the numbers and the table pick the
  // selected year's, and the upcoming list crosses into next year.
  const cal = useQuery(`calendar:${name}`, () => calendars.getCalendar({ name, year: 0 }));
  const scheduled = useScheduledJobs();
  const c = cal.data?.calendar;

  usePageChrome({ crumbs: [{ value: "Calendars", to: "/calendars" }, { label: "Calendar", value: name }] });

  const all = c?.holidays ?? [];
  const holidays = all.filter((h) => h.date.startsWith(`${year}-`));
  const banner = c ? coverageBanner(c.holidaysThrough, now) : null;
  const jobs = jobsUsing(scheduled.data, name);
  const years = new Set<number>([year]);
  for (let y = now.getFullYear() - 2; y <= now.getFullYear() + 5; y++) years.add(y);

  // From another tab the button only shows the editor, so an open draft is
  // never thrown away; on the Holidays tab it opens or closes it.
  const editHolidays = () => {
    setEditing((e) => (tab === "holidays" ? !e : true));
    setTab("holidays");
  };

  // The editor holds one year's draft, so the year stays put while it is open.
  const yearLocked = admin && editing;
  const lock = yearLocked ? { disabled: true, title: "Save or cancel your holiday edits first" } : {};
  const yearSwitcher = (
    <Flex align="center" gap="1">
      <IconButton size="xs" variant="outline" aria-label="Previous year" onClick={() => setYear((y) => y - 1)} {...lock}>
        <LuChevronLeft />
      </IconButton>
      <NativeSelect.Root size="xs" w="20" disabled={yearLocked}>
        <NativeSelect.Field aria-label="Year" value={year} onChange={(e) => setYear(Number(e.target.value))} {...lock}>
          {[...years]
            .sort((a, b) => a - b)
            .map((y) => (
              <option key={y} value={y}>
                {y}
              </option>
            ))}
        </NativeSelect.Field>
        <NativeSelect.Indicator />
      </NativeSelect.Root>
      <IconButton size="xs" variant="outline" aria-label="Next year" onClick={() => setYear((y) => y + 1)} {...lock}>
        <LuChevronRight />
      </IconButton>
    </Flex>
  );

  return (
    <>
      {cal.error && !c && <ErrorState message={cal.error} onRetry={cal.reload} />}
      {cal.loading && !c && <Loading />}
      {banner && (
        <Alert.Root status="warning" role="alert" mb="3">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{banner}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      {c && (
        <>
          <Box as="section" role="region" aria-label={`Calendar ${name}`} {...card} mb="3">
            <Flex align="center" justify="space-between" gap="3" wrap="wrap">
              <Flex align="center" gap="3" minW="0" wrap="wrap">
                <Flex align="center" justify="center" flexShrink={0} w="9" h="9" rounded="md" bg="brand.tint" color="brand.solid">
                  <LuCalendarDays aria-hidden size={18} />
                </Flex>
                <Heading as="h1" fontSize="18px" fontWeight="semibold" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={name} maxW="full">
                  {name}
                </Heading>
                <CoveragePill coverage={coverageOf(c.holidaysThrough, now)} />
              </Flex>
              {admin && (
                <Flex gap="2" wrap="wrap">
                  <Button size="sm" variant="outline" onClick={() => setDialog("weekend")}>
                    Edit weekend
                  </Button>
                  <Button size="sm" variant="outline" onClick={editHolidays}>
                    <LuPencil aria-hidden /> Edit holidays
                  </Button>
                  <Button size="sm" variant="outline" colorPalette="red" onClick={() => setDialog("delete")}>
                    Delete
                  </Button>
                </Flex>
              )}
            </Flex>
            <Grid templateColumns={{ base: "repeat(2, minmax(0, 1fr))", md: "repeat(4, max-content)" }} gap={{ base: "3", md: "0" }} mt="3" pt="3" borderTopWidth="1px" borderColor="card.border">
              <Kpi label={`Business days in ${year}`}>{businessDays(year, c.weekendDays, holidays)}</Kpi>
              <Kpi label={`Holidays in ${year}`}>{holidays.length}</Kpi>
              <Kpi label="Weekend">{weekendText(c.weekendDays)}</Kpi>
              <Kpi label="Holidays entered through">
                {c.holidaysThrough ? <span title={c.holidaysThrough}>{formatCivilDate(c.holidaysThrough)}</span> : <Text as="span" color="fg.muted">none</Text>}
              </Kpi>
            </Grid>
            {!admin && (
              <Text fontSize="13px" color="fg.muted" mt="3">
                Only admin tokens can change calendars.
              </Text>
            )}
          </Box>

          <Grid templateColumns={{ base: "minmax(0, 1fr)", xl: "minmax(0, 1fr) 420px" }} gap="3" alignItems="start">
            <Flex direction="column" gap="3" minW="0">
              <Box as="section" aria-label="Year view" {...card}>
                <SectionLabel icon={LuCalendarDays} right={yearSwitcher}>
                  Year {year}
                </SectionLabel>
                <YearHeatmap year={year} weekend={c.weekendDays} holidays={holidays} today={now} />
                <Box mt="3">
                  <HeatmapLegend />
                </Box>
              </Box>
              <Box as="section" aria-label="Upcoming" {...card}>
                <SectionLabel icon={LuCalendarClock}>Upcoming holidays</SectionLabel>
                <UpcomingHolidays holidays={all} today={now} />
              </Box>
            </Flex>

            <Box {...card}>
              <Tabs.Root value={tab} onValueChange={(e) => setTab(e.value as Tab)} lazyMount size="sm">
                <Tabs.List mb="3">
                  <Tabs.Trigger value="holidays">Holidays</Tabs.Trigger>
                  <Tabs.Trigger value="jobs">Jobs</Tabs.Trigger>
                  <Tabs.Trigger value="coverage">Coverage</Tabs.Trigger>
                </Tabs.List>
                <Tabs.Content value="holidays" p="0">
                  {admin && editing ? (
                    <HolidayEditor
                      key={year}
                      name={name}
                      year={year}
                      initial={holidays}
                      through={c.holidaysThrough}
                      onClose={() => setEditing(false)}
                      onSaved={() => {
                        setEditing(false);
                        cal.reload();
                      }}
                    />
                  ) : (
                    <DataTable columns={holidayColumns} data={holidays} caption={`Holidays in ${year}`} empty={`No holidays in ${year}.`} getRowId={(h) => h.date} />
                  )}
                </Tabs.Content>
                <Tabs.Content value="jobs" p="0">
                  {scheduled.error && <ErrorState message={scheduled.error} onRetry={scheduled.reload} />}
                  {scheduled.loading && !scheduled.data && <Loading />}
                  {scheduled.data && (
                    <DataTable
                      columns={jobColumns(now)}
                      data={jobs}
                      caption={`Jobs using ${name}`}
                      empty="No job uses this calendar."
                      getRowId={(s) => s.schedule?.jobName ?? ""}
                    />
                  )}
                </Tabs.Content>
                <Tabs.Content value="coverage" p="0">
                  <CoverageTab c={c} now={now} jobs={jobs} />
                </Tabs.Content>
              </Tabs.Root>
            </Box>
          </Grid>
          {dialog === "weekend" && (
            <EditWeekendDialog
              name={name}
              current={c.weekendDays}
              onClose={() => setDialog(null)}
              onDone={() => {
                setDialog(null);
                cal.reload();
              }}
            />
          )}
          {dialog === "delete" && (
            <DeleteCalendarDialog name={name} onClose={() => setDialog(null)} onDone={() => navigate("/calendars")} />
          )}
        </>
      )}
    </>
  );
}

function CoverageTab({ c, now, jobs }: { c: Calendar; now: Date; jobs: ScheduledJob[] }) {
  const coverage = coverageOf(c.holidaysThrough, now);
  const warnings = [...new Set(jobs.map((j) => j.schedule?.coverageWarning ?? "").filter((w) => w !== ""))];
  return (
    <Box fontSize="13px">
      <Flex align="center" gap="2" mb="2">
        <CoveragePill coverage={coverage} />
      </Flex>
      <Text mb="3">
        {c.holidaysThrough
          ? `The holiday list ends on ${c.holidaysThrough} (${coverage.days === null || coverage.days < 0 ? "already past" : `${coverage.days} days from today`}). Runs after that date ignore holidays.`
          : "No holidays have been entered. Runs on this calendar skip weekends only."}
      </Text>
      <Heading as="h3" fontSize="12px" fontWeight="semibold" color="fg.muted" mb="1">
        Warnings from the scheduler
      </Heading>
      {warnings.length === 0 ? (
        <Text color="fg.muted">None.</Text>
      ) : (
        warnings.map((w) => (
          <Text key={w} color="state.retrying.solid" mb="1">
            {w}
          </Text>
        ))
      )}
      <Flex gap="4" wrap="wrap" mt="3" pt="3" borderTopWidth="1px" borderColor="card.border" color="fg.muted">
        <When label="Created" t={c.createdAt} />
        <When label="Updated" t={c.updatedAt} />
      </Flex>
    </Box>
  );
}
