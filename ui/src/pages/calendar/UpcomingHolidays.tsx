import { Box, Flex, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";

import { weekdayOf } from "./dates";
import type { HolidayRow } from "./holidays";
import { inDays, upcomingHolidays } from "./yearGrid";

const shortMonth = new Intl.DateTimeFormat("en-US", { month: "short", timeZone: "UTC" });

// SectionLabel is the Airflow section title: a small icon and a 12 px
// semibold muted label, with optional controls on the right.
export function SectionLabel({ icon: Icon, children, right }: { icon: IconType; children: ReactNode; right?: ReactNode }) {
  return (
    <Flex align="center" justify="space-between" gap="2" mb="3" minH="8">
      <Flex as="h2" align="center" gap="1.5" fontSize="12px" fontWeight="semibold" color="fg.muted">
        <Icon aria-hidden size={14} />
        {children}
      </Flex>
      {right}
    </Flex>
  );
}

// DateBadge shows a date as a tear-off calendar leaf: the month on a purple
// band above the day number.
function DateBadge({ date }: { date: string }) {
  const [y, m, d] = date.split("-").map(Number);
  return (
    <Box
      flexShrink={0}
      w="44px"
      textAlign="center"
      rounded="md"
      overflow="hidden"
      borderWidth="1px"
      borderColor="card.border"
      bg="card.bg"
      position="relative"
      zIndex="1"
    >
      <Box bg="state.waiting.solid" color="white" fontSize="10px" fontWeight="semibold" lineHeight="16px" textTransform="uppercase" letterSpacing="0.04em">
        {shortMonth.format(new Date(Date.UTC(y, m - 1, d)))}
      </Box>
      <Box fontSize="17px" fontWeight="semibold" lineHeight="26px">
        {d}
      </Box>
    </Box>
  );
}

// UpcomingHolidays is a timeline of the next holidays from today, across
// the year's end: a date badge, the name, the weekday and the days to go.
export function UpcomingHolidays({ holidays, today, limit = 6 }: { holidays: readonly HolidayRow[]; today: Date; limit?: number }) {
  const next = upcomingHolidays(holidays, today, limit);
  if (next.length === 0) {
    return (
      <Text fontSize="13px" color="fg.muted">
        No upcoming holidays entered.
      </Text>
    );
  }
  return (
    // A vertical timeline on phones; across the card from md up.
    <Box
      as="ol"
      aria-label="Upcoming holidays"
      listStyleType="none"
      position="relative"
      display="grid"
      gridTemplateColumns={{ base: "minmax(0, 1fr)", md: `repeat(${limit}, minmax(0, 1fr))` }}
      gap={{ base: "3", md: "4" }}
    >
      {/* The timeline's spine runs behind the badges. */}
      {next.length > 1 && (
        <>
          <Box aria-hidden display={{ base: "block", md: "none" }} position="absolute" left="21px" top="20px" bottom="20px" w="2px" bg="card.border" />
          <Box
            aria-hidden
            display={{ base: "none", md: "block" }}
            position="absolute"
            top="21px"
            left="22px"
            w={`calc((100% + 16px) * ${(next.length - 1) / limit})`}
            h="2px"
            bg="card.border"
          />
        </>
      )}
      {next.map((h) => (
        <Flex as="li" key={h.date} direction={{ base: "row", md: "column" }} align={{ base: "center", md: "flex-start" }} gap={{ base: "3", md: "2" }} minW="0">
          <DateBadge date={h.date} />
          <Box minW="0" flex={{ base: "1", md: "initial" }} maxW="full">
            <Text fontSize="13px" fontWeight="semibold" lineClamp={2} overflowWrap="anywhere" title={h.name}>
              {h.name}
            </Text>
            <Text fontSize="12px" color="fg.muted">
              {weekdayOf(h.date)}
            </Text>
          </Box>
          <Box
            as="span"
            flexShrink={0}
            marginTop={{ base: "0", md: "auto" }}
            fontSize="12px"
            fontWeight="medium"
            rounded="full"
            px="2"
            py="0.5"
            bg={h.days <= 7 ? "brand.solid" : "brand.tint"}
            color={h.days <= 7 ? "white" : "fg"}
          >
            {inDays(h.days)}
          </Box>
        </Flex>
      ))}
    </Box>
  );
}
