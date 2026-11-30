import { Box, Link, Stack, Text } from "@chakra-ui/react";
import type { IconType } from "react-icons";
import { LuCalendarClock, LuCalendarDays, LuHouse, LuListChecks, LuPlay } from "react-icons/lu";
import { NavLink } from "react-router";

type Item = { to: string; label: string; icon: IconType; end?: boolean };

// Pages that do not exist yet get no item.
const items: Item[] = [
  { to: "/", label: "Home", icon: LuHouse, end: true },
  { to: "/jobs", label: "Jobs", icon: LuListChecks },
  { to: "/runs", label: "Runs", icon: LuPlay },
  { to: "/schedules", label: "Schedules", icon: LuCalendarClock },
  { to: "/calendars", label: "Calendars", icon: LuCalendarDays },
];

type Props = {
  // Called when a link is chosen; the narrow-screen drawer closes on it.
  onNavigate?: () => void;
};

export function Sidebar({ onNavigate }: Props) {
  return (
    <Stack gap="6" p="4" minW="56">
      <Text fontWeight="semibold" fontSize="md">
        Agentic Job Scheduler
      </Text>
      <Box as="nav" aria-label="Main">
        <Stack as="ul" gap="1" listStyleType="none" m="0" p="0">
          {items.map(({ to, label, icon: Icon, end }) => (
            <li key={to}>
              <Link
                asChild
                display="flex"
                alignItems="center"
                gap="2"
                px="3"
                py="2"
                rounded="md"
                color="fg"
                textDecoration="none"
                _hover={{ bg: "bg.muted", textDecoration: "none" }}
                _currentPage={{ bg: "bg.emphasized", fontWeight: "semibold" }}
              >
                <NavLink to={to} end={end} onClick={onNavigate}>
                  <Icon aria-hidden />
                  {label}
                </NavLink>
              </Link>
            </li>
          ))}
        </Stack>
      </Box>
    </Stack>
  );
}
