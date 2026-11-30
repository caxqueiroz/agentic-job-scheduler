import { Box, Button, Flex, Grid, Text } from "@chakra-ui/react";
import { useState } from "react";

import { hasScope } from "../api";
import { localDayKey } from "../time";
import type { Calendar } from "../gen/ajs/v1/calendar_pb";
import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { usePageChrome } from "../shell/pageChrome";
import { AppLink } from "../ui/AppLink";
import { PageHeader } from "../ui/PageHeader";
import { EmptyState, ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { useClients, useSession } from "../useSession";
import { weekdayShort } from "./calendarText";
import { CreateCalendarDialog } from "./calendar/CalendarDialogs";
import { coverageOf } from "./calendar/calendarCoverage";
import { CoveragePill } from "./calendar/CoveragePill";
import { shortDate } from "./calendar/dates";
import { jobsUsing, useScheduledJobs } from "./calendar/useCalendarJobs";

function Column({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Box role="group" aria-label={label} minW="0">
      <Text fontSize="12px" fontWeight="semibold" color="fg.muted" mb="1">
        {label}
      </Text>
      <Box fontSize="13px">{children}</Box>
    </Box>
  );
}

function CalendarCard({ cal, scheduled }: { cal: Calendar; scheduled: ScheduledJob[] | undefined }) {
  const { calendars } = useClients();
  const all = useQuery(`calendar-all:${cal.name}`, () => calendars.getCalendar({ name: cal.name, year: 0 }));
  const now = new Date();
  const todayKey = localDayKey(now);
  const holidays = all.data?.calendar?.holidays;
  const thisYear = holidays?.filter((h) => h.date.startsWith(`${now.getFullYear()}-`)).length;
  const next = holidays?.find((h) => h.date >= todayKey);
  const jobs = jobsUsing(scheduled, cal.name);
  return (
    <Box as="article" aria-label={cal.name} bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" overflow="hidden">
      <Flex align="center" justify="space-between" gap="2" px="3" py="2" borderBottomWidth="1px" borderColor="card.border" bg="bg.subtle">
        <Box minW="0" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" fontWeight="semibold" title={cal.name}>
          <AppLink to={`/calendars/${encodeURIComponent(cal.name)}`}>{cal.name}</AppLink>
        </Box>
        <CoveragePill coverage={coverageOf(cal.holidaysThrough, now)} />
      </Flex>
      <Grid templateColumns={{ base: "1fr 1fr", md: "repeat(4, minmax(0, 1fr))" }} gap="3" p="3">
        <Column label="Weekend">
          <Flex gap="1" wrap="wrap">
            {cal.weekendDays.length === 0 ? (
              <Text color="fg.muted">none</Text>
            ) : (
              cal.weekendDays.map((d) => (
                <Box key={d} as="span" bg="bg.emphasized" rounded="full" px="2" fontSize="12px">
                  {weekdayShort(d)}
                </Box>
              ))
            )}
          </Flex>
        </Column>
        <Column label="Holidays this year">{thisYear === undefined ? "…" : thisYear}</Column>
        <Column label="Next holiday">
          {holidays === undefined ? "…" : next ? <span title={next.date}>{`${shortDate(next.date)} · ${next.name}`}</span> : <Text color="fg.muted">none</Text>}
        </Column>
        <Column label="Used by">
          {scheduled === undefined ? (
            "…"
          ) : jobs.length === 0 ? (
            <Text color="fg.muted">no jobs</Text>
          ) : (
            <>
              <Text>{jobs.length === 1 ? "1 job" : `${jobs.length} jobs`}</Text>
              <Flex gap="2" wrap="wrap">
                {jobs.map((j) => (
                  <AppLink key={j.schedule?.jobName} to={`/jobs/${encodeURIComponent(j.schedule?.jobName ?? "")}`}>
                    {j.schedule?.jobName}
                  </AppLink>
                ))}
              </Flex>
            </>
          )}
        </Column>
      </Grid>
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
      <PageHeader title="Calendars">
        <Text color="fg.muted" mt="2">
          Business calendars: weekend days and the holidays your team enters. Jobs name one to skip those days.
        </Text>
      </PageHeader>
      {list.error && <ErrorState message={list.error} onRetry={list.reload} />}
      {list.loading && !list.data && <Loading />}
      {list.data &&
        (list.data.calendars.length === 0 ? (
          <Box bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" p="4">
            <EmptyState>
              No calendars yet. A calendar lists weekend days and holidays; a schedule that names one skips them.
            </EmptyState>
            {admin ? (
              <Button size="sm" onClick={() => setCreating(true)}>
                + New calendar
              </Button>
            ) : (
              <Text color="fg.muted" fontSize="13px">
                Only admin tokens can change calendars.
              </Text>
            )}
          </Box>
        ) : (
          <Grid gap="3">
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
