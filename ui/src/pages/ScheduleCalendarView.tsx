import { Box, Button, Flex, Grid, Heading, Link, Stack, Text, useBreakpointValue } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";
import { LuCalendarDays, LuPause } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import { formatCivilDate } from "../civilDate";
import { utcTitle, zoneTime } from "../time";
import { hhmm, jobHue, monthGrid, parseKey, weekDays, type CalEntry, type TimelineRow } from "./scheduleCalendar";

const maxChips = 3;
const maxDots = 4;
const weekdays = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
const shortMonth = new Intl.DateTimeFormat("en-US", { month: "short" });
// The holiday hatch: the waiting purple (as on the Calendars page), see-through.
const hatch = "repeating-linear-gradient(135deg, color-mix(in srgb, var(--chakra-colors-state-waiting-solid) 32%, transparent) 0 3px, transparent 3px 7px)";

// weekendBg is a light grey that sits on the card colour of either theme.
const weekendBg = { base: "#F1F5F9", _dark: "#1A2333" };

type Day = { key: string; inMonth: boolean };

const jobPath = (job: string) => `/jobs/${encodeURIComponent(job)}`;

// isWeekend is Saturday or Sunday of a day key.
function isWeekend(key: string): boolean {
  const d = parseKey(key)?.getDay();
  return d === 0 || d === 6;
}

function entryTitle(e: CalEntry): string {
  return e.at ? `${utcTitle(e.at)} · ${zoneTime(e.at, e.timeZone)}` : `${e.label} · ${e.timeZone}`;
}

// JobLink is a job's name as a quiet link: no underline, in the colour around it.
function JobLink({ job, children }: { job: string; children: ReactNode }) {
  return (
    <Link asChild color="inherit" textDecoration="none" _hover={{ textDecoration: "none" }} display="block" truncate focusRing="outside">
      <RouterLink to={jobPath(job)}>{children}</RouterLink>
    </Link>
  );
}

// Chip is one run in the job's colour: "16:00 catalogue".
function Chip({ e, style }: { e: CalEntry; style?: React.CSSProperties }) {
  const hue = jobHue(e.job);
  return (
    <Box
      as="li"
      listStyleType="none"
      title={entryTitle(e)}
      data-hue={hue}
      colorPalette={hue}
      bg="colorPalette.subtle"
      color="colorPalette.fg"
      borderLeftWidth="3px"
      borderColor="colorPalette.solid"
      rounded="sm"
      px="1.5"
      fontSize="12px"
      lineHeight="18px"
      minW="0"
      _hover={{ bg: "colorPalette.muted" }}
      style={style}
    >
      <JobLink job={e.job}>
        {e.at ? (
          <>
            <Text as="span" fontWeight="semibold" fontVariantNumeric="tabular-nums">
              {hhmm(e.at)}
            </Text>{" "}
            {e.job}
          </>
        ) : (
          e.label
        )}
      </JobLink>
    </Box>
  );
}

function HolidayStripe({ names }: { names: string[] }) {
  if (names.length === 0) {
    return null;
  }
  return (
    <Box mb="1">
      <Box h="3px" bg="state.waiting.solid" rounded="full" />
      {names.map((n) => (
        <Text key={n} fontSize="11px" lineHeight="16px" color="purple.fg" fontWeight="medium" truncate>
          {n}
        </Text>
      ))}
    </Box>
  );
}

function DateNumber({ date, today, muted }: { date: number; today: boolean; muted?: boolean }) {
  return (
    <Flex
      aria-hidden="true"
      align="center"
      justify="center"
      minW="22px"
      h="22px"
      px="1"
      rounded="full"
      fontSize="12px"
      fontWeight="semibold"
      bg={today ? "brand.solid" : undefined}
      color={today ? "white" : muted ? "fg.subtle" : "fg.muted"}
    >
      {date}
    </Flex>
  );
}

const frame = { bg: "card.bg", borderWidth: "1px", borderColor: "card.border", rounded: "md", overflow: "hidden" } as const;

type CalendarProps = {
  view: "week" | "month";
  anchorKey: string;
  todayKey: string;
  runs: Map<string, CalEntry[]>;
  holidays: Map<string, string[]>;
};

// ScheduleCalendar draws the upcoming runs as a month grid or a week time
// grid on wide screens, and a day-by-day agenda of the busy days on a phone.
export function ScheduleCalendar({ view, anchorKey, todayKey, runs, holidays }: CalendarProps) {
  const narrow = useBreakpointValue({ base: true, md: false }, { fallback: "md" }) ?? false;
  const anchor = parseKey(anchorKey) ?? new Date();
  const weeks: Day[][] =
    view === "month" ? monthGrid(anchor.getFullYear(), anchor.getMonth() + 1) : [weekDays(anchorKey).map((key) => ({ key, inMonth: true }))];
  if (narrow) {
    return <Agenda days={weeks.flat()} runs={runs} holidays={holidays} />;
  }
  return view === "month" ? (
    <MonthGrid weeks={weeks} todayKey={todayKey} runs={runs} holidays={holidays} />
  ) : (
    <WeekGrid days={weeks[0].map((d) => d.key)} todayKey={todayKey} runs={runs} holidays={holidays} />
  );
}

function Agenda({ days, runs, holidays }: { days: Day[]; runs: Map<string, CalEntry[]>; holidays: Map<string, string[]> }) {
  const busy = days.filter((d) => d.inMonth && ((runs.get(d.key)?.length ?? 0) > 0 || (holidays.get(d.key)?.length ?? 0) > 0));
  if (busy.length === 0) {
    return <Text color="fg.muted">No runs in this period.</Text>;
  }
  return (
    <Stack gap="2">
      {busy.map((d) => (
        <Box key={d.key} {...frame} p="3">
          <Heading as="h3" fontSize="13px" fontWeight="semibold" mb="1">
            {formatCivilDate(d.key)}
          </Heading>
          <HolidayStripe names={holidays.get(d.key) ?? []} />
          <Stack as="ul" gap="1" m="0" p="0">
            {(runs.get(d.key) ?? []).map((e, i) => (
              <Chip key={i} e={e} />
            ))}
          </Stack>
        </Box>
      ))}
    </Stack>
  );
}

function MonthGrid({ weeks, todayKey, runs, holidays }: { weeks: Day[][]; todayKey: string; runs: Map<string, CalEntry[]>; holidays: Map<string, string[]> }) {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const expand = (key: string) => setExpanded((s) => new Set(s).add(key));
  return (
    <Box {...frame}>
      <Grid templateColumns="repeat(7, minmax(0, 1fr))" borderBottomWidth="1px" borderColor="card.border" bg="card.bg">
        {weekdays.map((w) => (
          <Text key={w} fontSize="12px" fontWeight="semibold" color="fg.muted" px="2" py="1.5">
            {w}
          </Text>
        ))}
      </Grid>
      <Grid templateColumns="repeat(7, minmax(0, 1fr))" gap="1px" bg="card.border">
        {weeks.flat().map((d) => {
          const names = d.inMonth ? (holidays.get(d.key) ?? []) : [];
          const entries = d.inMonth ? (runs.get(d.key) ?? []) : [];
          const limit = expanded.has(d.key) ? entries.length : maxChips;
          const hidden = entries.length - limit;
          return (
            <Box
              key={d.key}
              role="group"
              aria-label={formatCivilDate(d.key)}
              title={names.length > 0 ? names.join("\n") : undefined}
              data-holiday={names.length > 0 ? "true" : undefined}
              data-outside={d.inMonth ? undefined : "true"}
              p="1.5"
              minH="28"
              minW="0"
              bg={!d.inMonth || isWeekend(d.key) ? weekendBg : "card.bg"}
            >
              <HolidayStripe names={names} />
              <Flex mb="1">
                <DateNumber date={parseKey(d.key)?.getDate() ?? 0} today={d.key === todayKey} muted={!d.inMonth} />
              </Flex>
              <Stack as="ul" gap="2px" m="0" p="0">
                {entries.slice(0, limit).map((e, i) => (
                  <Chip key={i} e={e} />
                ))}
              </Stack>
              {hidden > 0 && (
                <Button size="2xs" variant="plain" color="fg.muted" px="1" h="5" fontWeight="semibold" onClick={() => expand(d.key)}>
                  {`+${hidden} more`}
                </Button>
              )}
            </Box>
          );
        })}
      </Grid>
    </Box>
  );
}

const hourPx = 28;
const chipPx = 20;
const maxLanes = 4;
const gutter = "52px";

// lanes lays out the timed runs of a day: runs whose chips would overlap share
// the width, at most maxLanes side by side; the rest fold into the last lane.
function lanes(entries: CalEntry[]): Array<{ e: CalEntry; lane: number; of: number; more?: CalEntry[] }> {
  const chipMin = (chipPx / hourPx) * 60;
  const minutes = (e: CalEntry) => (e.at ? e.at.getHours() * 60 + e.at.getMinutes() : 0);
  const groups: CalEntry[][] = [];
  let end = -Infinity;
  for (const e of entries) {
    const m = minutes(e);
    if (m < end) {
      groups[groups.length - 1].push(e);
    } else {
      groups.push([e]);
    }
    end = Math.max(end, m + chipMin);
  }
  return groups.flatMap((g) => {
    if (g.length <= maxLanes) {
      return g.map((e, i) => ({ e, lane: i, of: g.length }));
    }
    const shown = g.slice(0, maxLanes - 1).map((e, i) => ({ e, lane: i, of: maxLanes }));
    return [...shown, { e: g[maxLanes - 1], lane: maxLanes - 1, of: maxLanes, more: g.slice(maxLanes - 1) }];
  });
}

function WeekGrid({ days, todayKey, runs, holidays }: { days: string[]; todayKey: string; runs: Map<string, CalEntry[]>; holidays: Map<string, string[]> }) {
  const cols = `${gutter} repeat(7, minmax(0, 1fr))`;
  const height = 24 * hourPx;
  return (
    <Box {...frame}>
      <Grid templateColumns={cols} borderBottomWidth="1px" borderColor="card.border">
        <Box bg="card.bg" />
        {days.map((key) => {
          const d = parseKey(key) as Date;
          const today = key === todayKey;
          return (
            <Box key={key} px="2" py="1.5" minW="0" borderLeftWidth="1px" borderColor="card.border" bg={today ? "brand.tint" : isWeekend(key) ? weekendBg : "card.bg"}>
              <Flex align="center" gap="1.5">
                <Text fontSize="12px" fontWeight="semibold" color="fg.muted">
                  {weekdays[(d.getDay() + 6) % 7]}
                </Text>
                <DateNumber date={d.getDate()} today={today} />
              </Flex>
              <HolidayStripe names={holidays.get(key) ?? []} />
            </Box>
          );
        })}
      </Grid>
      <Grid templateColumns={cols}>
        <Box position="relative" h={`${height}px`} bg="card.bg">
          {Array.from({ length: 24 }, (_, h) => (
            <Text
              key={h}
              position="absolute"
              top={`${h * hourPx}px`}
              right="2"
              fontSize="11px"
              lineHeight="16px"
              color="fg.muted"
              fontVariantNumeric="tabular-nums"
              aria-hidden="true"
            >
              {`${String(h).padStart(2, "0")}:00`}
            </Text>
          ))}
        </Box>
        {days.map((key) => (
          <WeekDay key={key} dayKey={key} today={key === todayKey} entries={runs.get(key) ?? []} names={holidays.get(key) ?? []} />
        ))}
      </Grid>
    </Box>
  );
}

function WeekDay({ dayKey, today, entries, names }: { dayKey: string; today: boolean; entries: CalEntry[]; names: string[] }) {
  const dense = entries.filter((e) => !e.at);
  const timed = entries.filter((e) => e.at);
  const bandPx = 26;
  const lines = `repeating-linear-gradient(to bottom, transparent 0 ${hourPx - 1}px, var(--chakra-colors-card-border) ${hourPx - 1}px ${hourPx}px)`;
  return (
    <Box
      role="group"
      aria-label={formatCivilDate(dayKey)}
      title={names.length > 0 ? names.join("\n") : undefined}
      data-holiday={names.length > 0 ? "true" : undefined}
      position="relative"
      h={`${24 * hourPx}px`}
      minW="0"
      borderLeftWidth="1px"
      borderColor="card.border"
      bg={today ? "brand.tint" : isWeekend(dayKey) ? weekendBg : "card.bg"}
      backgroundImage={names.length > 0 ? `${lines}, ${hatch}` : lines}
    >
      {dense.map((e, i) => {
        const hue = jobHue(e.job);
        return (
          <Flex
            key={e.job}
            title={entryTitle(e)}
            data-hue={hue}
            colorPalette={hue}
            position="absolute"
            top="0"
            bottom="0"
            right={`${i * bandPx}px`}
            w={`${bandPx - 2}px`}
            bg="colorPalette.subtle"
            borderLeftWidth="3px"
            borderColor="colorPalette.solid"
            color="colorPalette.fg"
            justify="center"
            align="flex-start"
            pt="2"
          >
            <Text fontSize="11px" lineHeight="14px" css={{ writingMode: "vertical-rl" }} whiteSpace="nowrap">
              <Text as="span" fontWeight="semibold">
                {e.job}
              </Text>
              {e.every ? (
                <>
                  {" · "}
                  <Text as="span">{`every ${e.every} min`}</Text>
                </>
              ) : null}
            </Text>
          </Flex>
        );
      })}
      <Box as="ul" position="absolute" inset="0" right={`${dense.length * bandPx + 2}px`} m="0" p="0">
        {lanes(timed).map(({ e, lane, of, more }, i) => {
          const at = e.at as Date;
          const style = {
            position: "absolute",
            top: `${((at.getHours() * 60 + at.getMinutes()) / 1440) * 100}%`,
            left: `calc(${(lane / of) * 100}% + 2px)`,
            width: `calc(${100 / of}% - 4px)`,
            height: `${chipPx}px`,
            overflow: "hidden",
            whiteSpace: "nowrap",
            zIndex: 1,
          } as const;
          if (more) {
            return (
              <Box
                as="li"
                key={i}
                listStyleType="none"
                style={style}
                title={more.map((m) => entryTitle(m)).join("\n")}
                bg="bg.emphasized"
                color="fg"
                rounded="sm"
                fontSize="12px"
                lineHeight="20px"
                textAlign="center"
              >
                {`+${more.length}`}
              </Box>
            );
          }
          return <Chip key={i} e={e} style={style} />;
        })}
      </Box>
    </Box>
  );
}

type TimelineProps = { rows: TimelineRow[]; days: string[]; todayKey: string };

// cellText says what a timeline cell holds, for its hover title and its name.
function cellText(r: TimelineRow, key: string, times: Date[]): string {
  const parts: string[] = [];
  const holiday = r.holidays.get(key);
  if (holiday) {
    parts.push(`${holiday} (holiday${r.calendar ? `, calendar ${r.calendar}` : ""})`);
  }
  if (r.paused) {
    parts.push("paused");
  } else if (r.denseDays.has(key)) {
    parts.push(r.every ? `every ${r.every} min` : "runs all day");
  } else if (times.length > 0) {
    parts.push(times.map(hhmm).join(", "));
  } else {
    parts.push("no runs");
  }
  return `${formatCivilDate(key)}: ${parts.join(" · ")}`;
}

function TimelineCell({ r, dayKey, today }: { r: TimelineRow; dayKey: string; today: boolean }) {
  const times = r.days.get(dayKey) ?? [];
  const holiday = r.holidays.has(dayKey);
  const weekend = isWeekend(dayKey);
  const text = cellText(r, dayKey, times);
  return (
    <Flex
      role="cell"
      aria-label={text}
      title={text}
      data-day={dayKey}
      data-holiday={holiday ? "true" : undefined}
      data-weekend={weekend ? "true" : undefined}
      align="center"
      justify="center"
      gap="3px"
      minW="0"
      px="0.5"
      borderLeftWidth="1px"
      borderColor="card.border"
      bg={today ? "brand.tint" : weekend ? weekendBg : undefined}
      backgroundImage={holiday ? hatch : undefined}
    >
      {r.denseDays.has(dayKey) ? (
        <Text
          as="span"
          bg="colorPalette.subtle"
          color="colorPalette.fg"
          borderWidth="1px"
          borderColor="colorPalette.muted"
          rounded="full"
          px="1"
          fontSize="11px"
          lineHeight="16px"
          fontWeight="medium"
          whiteSpace="nowrap"
          truncate
          aria-hidden="true"
        >
          {r.every ? `every ${r.every} min` : "all day"}
        </Text>
      ) : times.length > maxDots ? (
        <>
          <Box data-dot w="7px" h="7px" rounded="full" bg="colorPalette.solid" flexShrink={0} />
          <Text as="span" fontSize="11px" fontWeight="semibold" color="colorPalette.fg" aria-hidden="true">
            {`×${times.length}`}
          </Text>
        </>
      ) : (
        times.map((t) => <Box key={t.getTime()} data-dot w="7px" h="7px" rounded="full" bg="colorPalette.solid" flexShrink={0} />)
      )}
    </Flex>
  );
}

// CalendarChip names the job's calendar; on a phone the row has no room, and
// the schedule card below says it.
function CalendarChip({ name }: { name: string }) {
  return (
    <Flex as="span" display={{ base: "none", md: "flex" }} align="center" gap="1" bg="bg.muted" color="fg" rounded="full" px="1.5" fontSize="11px" lineHeight="18px" flexShrink={0} title={`Calendar ${name}`}>
      <LuCalendarDays aria-hidden="true" size={11} />
      <span>{name}</span>
    </Flex>
  );
}

export function PausedBadge({ note }: { note?: string }) {
  const text = note ? `Paused: ${note}` : "Paused";
  return (
    <Flex as="span" align="center" gap="1" bg="bg.emphasized" color="fg" rounded="full" px="2" fontSize="12px" lineHeight="20px" minW="0" title={text}>
      <LuPause aria-hidden="true" size={12} style={{ flexShrink: 0 }} />
      <Text as="span" truncate>
        {text}
      </Text>
    </Flex>
  );
}

// The job column is narrower on a phone, where the days scroll under it.
const nameCol = { base: "136px", md: "minmax(200px, 260px)" };
const dayMin = { base: 76, md: 64 };

// ScheduleTimeline draws one row per job over the next days: a dot per run,
// "every N min" for a dense schedule, weekends shaded, the job's holidays
// hatched, and today's column highlighted. It scrolls sideways on a phone,
// with the job names held in place.
export function ScheduleTimeline({ rows, days, todayKey }: TimelineProps) {
  const cols = {
    base: `${nameCol.base} repeat(${days.length}, minmax(${dayMin.base}px, 1fr))`,
    md: `${nameCol.md} repeat(${days.length}, minmax(${dayMin.md}px, 1fr))`,
  };
  const minW = { base: `${136 + days.length * dayMin.base}px`, md: `${200 + days.length * dayMin.md}px` };
  return (
    <Box {...frame} overflow="auto">
      <Box role="table" aria-label="Timeline" minW={minW}>
        <Grid role="row" templateColumns={cols} borderBottomWidth="1px" borderColor="card.border">
          <Flex role="columnheader" align="center" px="3" py="1.5" fontSize="12px" fontWeight="semibold" color="fg.muted" position="sticky" left="0" bg="card.bg" zIndex={1}>
            Job
          </Flex>
          {days.map((key, i) => {
            const d = parseKey(key) as Date;
            const today = key === todayKey;
            return (
              <Flex
                key={key}
                role="columnheader"
                aria-current={today ? "date" : undefined}
                aria-label={formatCivilDate(key)}
                data-day={key}
                direction="column"
                align="center"
                py="1"
                borderLeftWidth="1px"
                borderColor="card.border"
                bg={today ? "brand.tint" : isWeekend(key) ? weekendBg : undefined}
              >
                <Text fontSize="11px" lineHeight="14px" color={today ? "brand.solid" : "fg.muted"} fontWeight={today ? "semibold" : "medium"}>
                  {i === 0 || d.getDate() === 1 ? `${weekdays[(d.getDay() + 6) % 7]} · ${shortMonth.format(d)}` : weekdays[(d.getDay() + 6) % 7]}
                </Text>
                <DateNumber date={d.getDate()} today={today} />
              </Flex>
            );
          })}
        </Grid>
        {rows.length === 0 && (
          <Text px="3" py="4" color="fg.muted">
            No schedules yet.
          </Text>
        )}
        {rows.map((r) => {
          const hue = jobHue(r.job);
          return (
            <Grid
              key={r.job}
              role="row"
              aria-label={r.job}
              data-paused={r.paused ? "true" : undefined}
              templateColumns={cols}
              colorPalette={r.paused ? "gray" : hue}
              borderBottomWidth="1px"
              borderColor="card.border"
              _last={{ borderBottomWidth: "0" }}
              minH="14"
              _hover={{ "& > [role=rowheader]": { bg: "bg.subtle" } }}
            >
              <Box role="rowheader" px="3" py="2" minW="0" position="sticky" left="0" bg="card.bg" zIndex={1}>
                <Flex align="center" gap="1.5" minW="0">
                  <Box w="8px" h="8px" rounded="full" bg={r.paused ? "fg.subtle" : "colorPalette.solid"} flexShrink={0} aria-hidden="true" />
                  <Box minW="0" flex="1" fontSize="13px" fontWeight="semibold" color={r.paused ? "fg.muted" : "link"} title={r.job}>
                    <JobLink job={r.job}>{r.job}</JobLink>
                  </Box>
                  {r.paused && <PausedBadge />}
                  {r.calendar && <CalendarChip name={r.calendar} />}
                </Flex>
                <Text fontSize="12px" lineHeight="16px" color="fg.muted" truncate title={r.description} mt="0.5" pl="14px">
                  {r.description}
                </Text>
              </Box>
              {days.map((key) => (
                <TimelineCell key={key} r={r} dayKey={key} today={key === todayKey} />
              ))}
            </Grid>
          );
        })}
      </Box>
    </Box>
  );
}

// TimelineLegend explains the marks of the timeline.
export function TimelineLegend() {
  const swatch = (props: Record<string, string>) => <Box w="14px" h="14px" rounded="sm" borderWidth="1px" borderColor="card.border" {...props} />;
  const items: [ReactNode, string][] = [
    [<Box w="7px" h="7px" rounded="full" bg="fg.muted" />, "one run"],
    [<Text as="span" fontSize="11px" fontWeight="semibold" color="fg.muted">×N</Text>, "more than 4 runs"],
    [<Box w="14px" h="14px" rounded="sm" borderWidth="1px" borderColor="card.border" bg={weekendBg} />, "weekend"],
    [swatch({ backgroundImage: hatch }), "holiday"],
    [swatch({ bg: "brand.tint" }), "today"],
  ];
  return (
    <Flex gap="4" wrap="wrap" mt="2" fontSize="12px" color="fg.muted" aria-label="Legend" role="list">
      {items.map(([mark, label]) => (
        <Flex key={label} role="listitem" align="center" gap="1.5">
          <Flex w="16px" justify="center" aria-hidden="true">
            {mark}
          </Flex>
          {label}
        </Flex>
      ))}
    </Flex>
  );
}
