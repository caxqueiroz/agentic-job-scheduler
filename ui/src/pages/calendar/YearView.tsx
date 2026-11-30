import { Box, Flex, Grid, Heading, Text } from "@chakra-ui/react";

import type { Weekday } from "../../gen/ajs/v1/calendar_pb";
import { civil, isoWeekday, monthNames, monthWeeks, shortDate } from "./dates";
import type { HolidayRow } from "./holidays";

const letters = ["M", "T", "W", "T", "F", "S", "S"];

type Kind = "business" | "weekend" | "holiday";

function Cell({ date, day, kind, name, today }: { date: string; day: number; kind: Kind; name?: string; today: boolean }) {
  const title = name ? `${shortDate(date)}: ${name}` : kind === "weekend" ? `${shortDate(date)}: weekend` : undefined;
  return (
    <Box
      data-date={date}
      data-kind={kind}
      data-today={today ? "true" : undefined}
      title={title}
      textAlign="center"
      fontSize="11px"
      lineHeight="20px"
      h="20px"
      rounded="sm"
      bg={kind === "holiday" ? "state.waiting.solid" : kind === "weekend" ? "bg.emphasized" : "transparent"}
      color={kind === "holiday" ? "white" : kind === "weekend" ? "fg.muted" : "fg"}
      fontWeight={kind === "holiday" ? "semibold" : "normal"}
      outline={today ? "2px solid" : undefined}
      outlineColor={today ? "brand.solid" : undefined}
      outlineOffset="-1px"
    >
      {day}
    </Box>
  );
}

// YearView draws the 12 months of a year, Monday first: weekends shaded,
// holidays filled (their name on hover), today outlined.
export function YearView({ year, weekend, holidays, today }: { year: number; weekend: readonly Weekday[]; holidays: readonly HolidayRow[]; today: Date }) {
  const names = new Map(holidays.map((h) => [h.date, h.name]));
  const todayKey = civil(today.getFullYear(), today.getMonth() + 1, today.getDate());
  return (
    <Box>
      <Grid templateColumns="repeat(auto-fill, minmax(168px, 1fr))" gap="3">
        {monthNames.map((m, mi) => (
          <Box key={m} data-month={mi + 1} aria-label={`${m} ${year}`} role="group" borderWidth="1px" borderColor="card.border" rounded="md" p="2">
            <Heading as="h3" fontSize="13px" fontWeight="semibold" mb="1">
              {m}
            </Heading>
            <Grid templateColumns="repeat(7, 1fr)" gap="2px" aria-hidden>
              {letters.map((l, i) => (
                <Text key={i} fontSize="10px" color="fg.muted" textAlign="center">
                  {l}
                </Text>
              ))}
            </Grid>
            <Grid templateColumns="repeat(7, 1fr)" gap="2px">
              {monthWeeks(year, mi + 1)
                .flat()
                .map((d, i) => {
                  if (d === null) return <Box key={i} />;
                  const date = civil(year, mi + 1, d);
                  const name = names.get(date);
                  const kind: Kind = name !== undefined ? "holiday" : weekend.includes(isoWeekday(year, mi + 1, d)) ? "weekend" : "business";
                  return <Cell key={i} date={date} day={d} kind={kind} name={name} today={date === todayKey} />;
                })}
            </Grid>
          </Box>
        ))}
      </Grid>
      <Flex as="ul" aria-label="Legend" listStyleType="none" gap="4" wrap="wrap" mt="3" fontSize="12px" color="fg.muted">
        <Legend swatch="transparent" border label="Business day" />
        <Legend swatch="bg.emphasized" label="Weekend" />
        <Legend swatch="state.waiting.solid" label="Holiday" />
      </Flex>
    </Box>
  );
}

function Legend({ swatch, label, border }: { swatch: string; label: string; border?: boolean }) {
  return (
    <Flex as="li" align="center" gap="1">
      <Box w="12px" h="12px" rounded="sm" bg={swatch} borderWidth={border ? "1px" : undefined} borderColor="card.border" aria-hidden />
      {label}
    </Flex>
  );
}
