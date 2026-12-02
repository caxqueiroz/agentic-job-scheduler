import { Box, Button, Flex, Heading, Icon, Link, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { Link as RouterLink } from "react-router";

import type { PanelState } from "./panel";

// HomeLink is a Home link: the link blue, underlined only on hover.
export function HomeLink({ to, children, label, muted }: { to: string; children: ReactNode; label?: string; muted?: boolean }) {
  return (
    <Link
      asChild
      color={muted ? "fg.muted" : "link"}
      textDecoration="none"
      _hover={{ textDecoration: "underline", color: muted ? "fg" : "link" }}
      _focusVisible={{ outline: "2px solid", outlineColor: "colorPalette.focusRing", outlineOffset: "2px" }}
    >
      <RouterLink to={to} aria-label={label} title={label}>
        {children}
      </RouterLink>
    </Link>
  );
}

// InlineError is a panel's error and Retry, compact enough for a small card.
export function InlineError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <Flex role="alert" align="center" gap="2" fontSize="12px" color="fg.error" minW="0">
      <Text truncate title={message}>
        {message}
      </Text>
      <Button size="2xs" variant="outline" onClick={onRetry} flexShrink={0}>
        Retry
      </Button>
    </Flex>
  );
}

type CardProps = {
  title: string;
  icon: IconType;
  // Shown on the right of the header (a count, a select, a link).
  actions?: ReactNode;
  q?: PanelState;
  children: ReactNode;
};

// HomeCard is a titled card: a small icon and a 12 px muted title, actions
// on the right, and its content. Its error, with Retry, stays inside it.
export function HomeCard({ title, icon, actions, q, children }: CardProps) {
  return (
    <Flex as="section" direction="column" bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" minW="0" h="full">
      <Flex align="center" gap="2" minH="44px" px="4" py="2" borderBottomWidth="1px" borderColor="card.border" wrap="wrap">
        <Flex align="center" gap="1.5" color="fg.muted" flex="1" minW="0">
          <Icon as={icon} aria-hidden="true" boxSize="3.5" flexShrink={0} />
          <Heading as="h2" fontSize="12px" fontWeight="semibold" lineHeight="16px" color="fg.muted" truncate>
            {title}
          </Heading>
        </Flex>
        {actions}
      </Flex>
      <Box px="4" py="3" flex="1" minW="0">
        {q?.error && <InlineError message={q.error} onRetry={q.reload} />}
        {q && !q.error && q.loading && !q.ready && (
          <Text color="fg.muted" fontSize="13px" role="status">
            Loading…
          </Text>
        )}
        {(!q || q.ready) && children}
      </Box>
    </Flex>
  );
}
