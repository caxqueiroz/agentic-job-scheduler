import { Box, Button, Flex, Heading, SimpleGrid, Stack, Text, useBreakpointValue } from "@chakra-ui/react";
import { useState } from "react";

import { formatCivilDate } from "../civilDate";
import { utcTitle, zoneTime } from "../time";
import { AppLink } from "../ui/AppLink";
import { monthGrid, weekDays, parseKey, type CalEntry } from "./scheduleCalendar";

const maxEntries = 4;
const weekdays = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];

type Props = {
  view: "week" | "month";
  anchorKey: string;
  runs: Map<string, CalEntry[]>;
  holidays: Map<string, string[]>;
};

type Day = { key: string; inMonth: boolean };

function entryTitle(e: CalEntry): string {
  return e.at ? `${utcTitle(e.at)} · ${zoneTime(e.at, e.timeZone)}` : `Runs on this day · ${e.timeZone}`;
}

function Entry({ e }: { e: CalEntry }) {
  return (
    <Box as="li" listStyleType="none" fontSize="xs" truncate title={entryTitle(e)}>
      <AppLink to={`/jobs/${encodeURIComponent(e.job)}`}>{e.label}</AppLink>
    </Box>
  );
}

function Holidays({ names }: { names: string[] }) {
  return (
    <>
      {names.map((n) => (
        <Text key={n} fontSize="xs" color="fg.muted" fontStyle="italic">
          {n}
        </Text>
      ))}
    </>
  );
}

// ScheduleCalendar draws the upcoming runs: a month or week grid on wide
// screens, and a day-by-day agenda of the busy days on a phone.
export function ScheduleCalendar({ view, anchorKey, runs, holidays }: Props) {
  const narrow = useBreakpointValue({ base: true, md: false }, { fallback: "md" }) ?? false;
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const anchor = parseKey(anchorKey) ?? new Date();
  const weeks: Day[][] =
    view === "month" ? monthGrid(anchor.getFullYear(), anchor.getMonth() + 1) : [weekDays(anchorKey).map((key) => ({ key, inMonth: true }))];

  if (narrow) {
    const days = weeks.flat().filter((d) => d.inMonth && ((runs.get(d.key)?.length ?? 0) > 0 || (holidays.get(d.key)?.length ?? 0) > 0));
    if (days.length === 0) {
      return <Text color="fg.muted">No runs in this period.</Text>;
    }
    return (
      <Stack gap="3">
        {days.map((d) => (
          <Box key={d.key} borderWidth="1px" rounded="md" p="3" bg={holidays.has(d.key) ? "bg.muted" : undefined}>
            <Heading as="h3" size="sm" mb="1">
              {formatCivilDate(d.key)}
            </Heading>
            <Holidays names={holidays.get(d.key) ?? []} />
            <Stack as="ul" gap="1" m="0" p="0">
              {(runs.get(d.key) ?? []).map((e, i) => (
                <Entry key={i} e={e} />
              ))}
            </Stack>
          </Box>
        ))}
      </Stack>
    );
  }

  const expand = (key: string) => setExpanded((s) => new Set(s).add(key));
  return (
    <Box overflowX="auto">
      <SimpleGrid columns={7} gap="1" minW="2xl" mb="1">
        {weekdays.map((w) => (
          <Text key={w} fontSize="xs" fontWeight="semibold" color="fg.muted" px="1">
            {w}
          </Text>
        ))}
      </SimpleGrid>
      <SimpleGrid columns={7} gap="1" minW="2xl">
        {weeks.flat().map((d) => {
          const names = d.inMonth ? (holidays.get(d.key) ?? []) : [];
          const entries = d.inMonth ? (runs.get(d.key) ?? []) : [];
          const limit = view === "month" && !expanded.has(d.key) ? maxEntries : entries.length;
          const hidden = entries.length - limit;
          const date = parseKey(d.key);
          return (
            <Box
              key={d.key}
              role="group"
              aria-label={formatCivilDate(d.key)}
              title={names.length > 0 ? names.join("\n") : undefined}
              data-holiday={names.length > 0 ? "true" : undefined}
              data-outside={d.inMonth ? undefined : "true"}
              borderWidth="1px"
              rounded="md"
              p="1"
              minH={view === "week" ? "40" : "24"}
              minW="0"
              bg={names.length > 0 ? "bg.muted" : undefined}
              opacity={d.inMonth ? 1 : 0.4}
            >
              <Text fontSize="xs" fontWeight="semibold" aria-hidden="true">
                {date?.getDate()}
              </Text>
              <Holidays names={names} />
              <Stack as="ul" gap="0.5" m="0" p="0">
                {entries.slice(0, limit).map((e, i) => (
                  <Entry key={i} e={e} />
                ))}
              </Stack>
              {hidden > 0 && (
                <Flex>
                  <Button size="2xs" variant="plain" onClick={() => expand(d.key)}>
                    {`+${hidden} more`}
                  </Button>
                </Flex>
              )}
            </Box>
          );
        })}
      </SimpleGrid>
    </Box>
  );
}
