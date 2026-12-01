import { Box, Flex, Link, Text, VisuallyHidden } from "@chakra-ui/react";
import type { IconType } from "react-icons";
import { LuBookOpen, LuCalendarClock, LuCalendarDays, LuChartColumn, LuHouse, LuListChecks, LuPlay, LuShieldCheck } from "react-icons/lu";
import { NavLink } from "react-router";

import { hasScope } from "../api";
import { Scope } from "../gen/ajs/v1/token_pb";
import { useSession } from "../useSession";
import { UserMenu } from "./UserMenu";

type RailItem = { to: string; label: string; icon: IconType; end?: boolean };

// The look of a rail item: icon over label, 64 px tall.
const itemStyle = {
  display: "flex",
  flexDirection: "column",
  alignItems: "center",
  justifyContent: "center",
  gap: "1",
  h: "16",
  color: "inherit",
  textDecoration: "none",
  fontSize: "12px",
} as const;

const hoverStyle = { bg: { base: "blackAlpha.100", _dark: "whiteAlpha.100" }, textDecoration: "none" } as const;

const currentStyle = {
  "&[aria-current=page]": {
    background: "var(--chakra-colors-rail-active)",
    color: "white",
  },
} as const;

// Pages that do not exist yet get no item. Admin sits at the bottom.
const railItems: RailItem[] = [
  { to: "/", label: "Home", icon: LuHouse, end: true },
  { to: "/jobs", label: "Jobs", icon: LuListChecks },
  { to: "/runs", label: "Runs", icon: LuPlay },
  { to: "/schedules", label: "Schedules", icon: LuCalendarClock },
  { to: "/insights", label: "Insights", icon: LuChartColumn },
  { to: "/calendars", label: "Calendars", icon: LuCalendarDays },
];

// The Docs item links to the repo's docs folder; with no URL it is hidden.
const docsURL: string | undefined = import.meta.env.VITE_DOCS_URL || undefined;

type Props = {
  // Called when a link is chosen; the narrow-screen drawer closes on it.
  onNavigate?: () => void;
};

// Sidebar is the 64 px icon rail: logo, the page items, and Docs and the user
// menu pinned to the bottom. The narrow-screen drawer shows it too.
export function Sidebar({ onNavigate }: Props) {
  return (
    <Flex direction="column" w="16" h="full" bg="rail.bg" color="fg" align="stretch">
      <Link asChild h="14" display="flex" alignItems="center" justifyContent="center" fontWeight="bold" fontSize="sm" color={{ base: "rail.active", _dark: "link" }} textDecoration="none" _hover={{ textDecoration: "none" }}>
        <NavLink to="/" aria-label="Home" title="Agentic Job Scheduler" onClick={onNavigate}>
          AJS
        </NavLink>
      </Link>
      <Box as="nav" aria-label="Main">
        <Flex as="ul" direction="column" listStyleType="none" m="0" p="0">
          {railItems.map(({ to, label, icon: Icon, end }) => (
            <li key={to}>
              <Link asChild {...itemStyle} _hover={hoverStyle} css={currentStyle}>
                <NavLink to={to} end={end} onClick={onNavigate}>
                  <Icon size={20} aria-hidden />
                  <Text as="span">{label}</Text>
                </NavLink>
              </Link>
            </li>
          ))}
        </Flex>
      </Box>
      <Flex direction="column" mt="auto" align="stretch">
        <AdminItem onNavigate={onNavigate} />
        {docsURL && (
          <RailLink href={docsURL} label="Docs" />
        )}
        <UserMenu />
      </Flex>
    </Flex>
  );
}

// AdminItem opens /admin for an admin token. Any other token sees it greyed
// out and not a link, titled with why.
function AdminItem({ onNavigate }: Props) {
  const { session } = useSession();
  if (!hasScope(session?.scopes ?? [], Scope.ADMIN)) {
    return (
      <Box {...itemStyle} role="link" aria-disabled="true" title="Needs an admin token" opacity={0.4} cursor="not-allowed">
        <LuShieldCheck size={20} aria-hidden />
        <Text as="span">Admin</Text>
        {/* In parentheses so the Admin page's own note stays the only exact "Needs an admin token" text. */}
        <VisuallyHidden>(Needs an admin token)</VisuallyHidden>
      </Box>
    );
  }
  return (
    <Link asChild {...itemStyle} _hover={hoverStyle} css={currentStyle}>
      <NavLink to="/admin" onClick={onNavigate}>
        <LuShieldCheck size={20} aria-hidden />
        <Text as="span">Admin</Text>
      </NavLink>
    </Link>
  );
}

function RailLink({ href, label }: { href: string; label: string }) {
  return (
    <Link href={href} target="_blank" rel="noreferrer" {...itemStyle} _hover={hoverStyle}>
      <LuBookOpen size={20} aria-hidden />
      {label}
    </Link>
  );
}
