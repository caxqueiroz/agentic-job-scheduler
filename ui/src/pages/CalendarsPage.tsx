import { Box, Button, Flex, Grid, Heading, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuCalendarDays, LuCalendarRange } from "react-icons/lu";

import { hasScope } from "../api";
import type { Calendar } from "../gen/ajs/v1/calendar_pb";
import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { usePageChrome } from "../shell/pageChrome";
import { AppLink } from "../ui/AppLink";
import { ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { useClients, useSession } from "../useSession";
import { weekendText } from "./calendarText";
import { CreateCalendarDialog } from "./calendar/CalendarDialogs";
import { coverageOf } from "./calendar/calendarCoverage";
import { CoveragePill } from "./calendar/CoveragePill";
import type { HolidayRow } from "./calendar/holidays";
import { businessDays, inDays, upcomingHolidays } from "./calendar/yearGrid";
import { YearHeatmap } from "./calendar/YearHeatmap";
import { jobsUsing, useScheduledJobs } from "./calendar/useCalendarJobs";

const explainer = "A business calendar names the weekend days and the holidays your team enters; a job schedule that uses one skips those days.";

// statsLine sums up a calendar's year: "259 business days in 2026 · 2
// holidays · Next: Synthetic Winter Day, in 24 days".
function statsLine(cal: Calendar, holidays: readonly HolidayRow[], now: Date): string {
  const year = now.getFullYear();
  const ofYear = holidays.filter((h) => h.date.startsWith(`${year}-`));
  const [next] = upcomingHolidays(holidays, now, 1);
  return [
    `${businessDays(year, cal.weekendDays, ofYear)} business days in ${year}`,
    `${ofYear.length} ${ofYear.length === 1 ? "holiday" : "holidays"}`,
    next ? `Next: ${next.name}, ${inDays(next.days)}` : "No holiday ahead",
  ].join(" · ");
}

function JobChip({ job }: { job: ScheduledJob }) {
  const name = job.schedule?.jobName ?? "";
  return (
    <Box
      as="span"
      position="relative"
      zIndex="1"
      display="inline-block"
      maxW="full"
      bg="brand.tint"
      rounded="full"
      px="2"
      py="0.5"
      fontSize="12px"
      overflow="hidden"
      textOverflow="ellipsis"
      whiteSpace="nowrap"
      title={name}
    >
      <AppLink to={`/jobs/${encodeURIComponent(name)}`}>{name}</AppLink>
    </Box>
  );
}

// CalendarCard is one calendar: its name (the link covers the whole card),
// the coverage pill, a micro heatmap of this year, the year's numbers and the
// jobs that use it.
function CalendarCard({ cal, scheduled }: { cal: Calendar; scheduled: ScheduledJob[] | undefined }) {
  const { calendars } = useClients();
  const all = useQuery(`calendar-all:${cal.name}`, () => calendars.getCalendar({ name: cal.name, year: 0 }));
  const now = new Date();
  const holidays = all.data?.calendar?.holidays;
  const jobs = jobsUsing(scheduled, cal.name);
  return (
    <Box
      as="article"
      aria-label={cal.name}
      position="relative"
      bg="card.bg"
      borderWidth="1px"
      borderColor="card.border"
      rounded="md"
      p="3"
      minW="0"
      display="flex"
      flexDirection="column"
      gap="3"
      transition="border-color 0.15s, box-shadow 0.15s"
      _hover={{ borderColor: "brand.solid", shadow: "sm" }}
      _focusWithin={{ borderColor: "brand.solid" }}
    >
      <Flex align="flex-start" justify="space-between" gap="2" wrap="wrap">
        <Flex align="center" gap="2" minW="0" flex="1 1 180px">
          <Flex align="center" justify="center" flexShrink={0} w="8" h="8" rounded="md" bg="brand.tint" color="brand.solid">
            <LuCalendarDays aria-hidden size={16} />
          </Flex>
          <Box minW="0">
            <Box
              fontSize="15px"
              fontWeight="semibold"
              overflow="hidden"
              textOverflow="ellipsis"
              whiteSpace="nowrap"
              title={cal.name}
              css={{ "& a::after": { content: '""', position: "absolute", inset: 0, borderRadius: "md" } }}
            >
              <AppLink to={`/calendars/${encodeURIComponent(cal.name)}`}>{cal.name}</AppLink>
            </Box>
            <Text fontSize="12px" color="fg.muted" whiteSpace="nowrap">
              Weekend: {weekendText(cal.weekendDays)}
            </Text>
          </Box>
        </Flex>
        <CoveragePill coverage={coverageOf(cal.holidaysThrough, now)} />
      </Flex>
      <Box maxW="440px">
        <YearHeatmap size="micro" year={now.getFullYear()} weekend={cal.weekendDays} holidays={holidays ?? []} today={now} />
      </Box>
      <Text data-testid="stats" fontSize="13px" color="fg.muted">
        {holidays === undefined ? "…" : statsLine(cal, holidays, now)}
      </Text>
      <Box role="group" aria-label="Used by" borderTopWidth="1px" borderColor="card.border" pt="2" mt="auto">
        <Text fontSize="12px" fontWeight="semibold" color="fg.muted" mb="1">
          Used by
        </Text>
        {scheduled === undefined ? (
          <Text fontSize="13px">…</Text>
        ) : jobs.length === 0 ? (
          <Text fontSize="13px" color="fg.muted">
            No job uses it yet
          </Text>
        ) : (
          <Flex gap="1.5" wrap="wrap">
            {jobs.map((j) => (
              <JobChip key={j.schedule?.jobName} job={j} />
            ))}
          </Flex>
        )}
      </Box>
    </Box>
  );
}

// CalendarsPage lists the namespace's business calendars as cards. Admin
// tokens can create one.
export function CalendarsPage() {
  const { calendars } = useClients();
  const { session } = useSession();
  const admin = hasScope(session?.scopes ?? [], Scope.ADMIN);
  const list = useQuery("calendars", () => calendars.listCalendars({ pageSize: 100 }));
  const scheduled = useScheduledJobs();
  const [creating, setCreating] = useState(false);

  usePageChrome({
    crumbs: [{ value: "Calendars" }],
    actions: admin ? (
      <Button size="sm" onClick={() => setCreating(true)}>
        + New calendar
      </Button>
    ) : undefined,
  });

  return (
    <>
      <Box mb="4">
        <Heading as="h1" fontSize="18px" fontWeight="semibold">
          Calendars
        </Heading>
        <Text color="fg.muted" fontSize="13px" mt="1">
          Weekend days and holidays per calendar. Jobs that name a calendar skip those days.
        </Text>
      </Box>
      {list.error && <ErrorState message={list.error} onRetry={list.reload} />}
      {list.loading && !list.data && <Loading />}
      {list.data &&
        (list.data.calendars.length === 0 ? (
          <Flex direction="column" align="center" textAlign="center" gap="3" bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" px="4" py="10">
            <Flex align="center" justify="center" w="12" h="12" rounded="full" bg="brand.tint" color="brand.solid">
              <LuCalendarRange aria-hidden size={24} />
            </Flex>
            <Text fontWeight="semibold">No calendars yet</Text>
            <Text color="fg.muted" fontSize="13px" maxW="md">
              {explainer}
            </Text>
            {admin ? (
              <Button size="sm" onClick={() => setCreating(true)}>
                + New calendar
              </Button>
            ) : (
              <Text color="fg.muted" fontSize="13px">
                Only admin tokens can change calendars.
              </Text>
            )}
          </Flex>
        ) : (
          <Grid templateColumns={{ base: "minmax(0, 1fr)", md: "repeat(2, minmax(0, 1fr))", xl: "repeat(3, minmax(0, 1fr))" }} gap="3">
            {list.data.calendars.map((c) => (
              <CalendarCard key={c.name} cal={c} scheduled={scheduled.data} />
            ))}
          </Grid>
        ))}
      {creating && (
        <CreateCalendarDialog
          onClose={() => setCreating(false)}
          onDone={() => {
            setCreating(false);
            list.reload();
          }}
        />
      )}
    </>
  );
}
