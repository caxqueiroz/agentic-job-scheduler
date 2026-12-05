import { Box, Flex, Link, Text } from "@chakra-ui/react";
import type { ComponentType } from "react";
import { NavLink, useParams } from "react-router";

import { hasScope } from "../../api";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { usePageChrome } from "../../shell/pageChrome";
import { PageHeader } from "../../ui/PageHeader";
import { NotFound } from "../../ui/States";
import { useSession } from "../../useSession";
import { AboutTab } from "./AboutTab";
import { AccessTab } from "./AccessTab";
import { SlackTab } from "./SlackTab";
import { TokensTab } from "./TokensTab";
import { WebhooksTab } from "./WebhooksTab";

// The Admin page's tabs, in display order; key is the last URL segment.
// eslint-disable-next-line react-refresh/only-export-components
export const adminTabs = [
  { key: "tokens", label: "Tokens" },
  { key: "access", label: "Access" },
  { key: "webhooks", label: "Webhooks" },
  { key: "slack", label: "Slack" },
  { key: "about", label: "About" },
] as const;

type AdminTab = (typeof adminTabs)[number]["key"];

const tabBodies: Record<AdminTab, ComponentType> = {
  tokens: TokensTab,
  access: AccessTab,
  webhooks: WebhooksTab,
  slack: SlackTab,
  about: AboutTab,
};

// The rail's Admin item (shell/Sidebar.tsx) has the same title.
const needsAdmin = "Needs an admin token";

// AdminPage is /admin/:tab: the namespace's tokens, webhooks, Slack alerts
// and the About facts. Everything here needs scope admin; any other token
// sees only a note, and no tab mounts, so no admin call is made.
export function AdminPage() {
  const { session } = useSession();
  const isAdmin = hasScope(session?.scopes ?? [], Scope.ADMIN);
  const key = useParams().tab ?? "";
  const tab = adminTabs.find((t) => t.key === key);
  usePageChrome({
    crumbs:
      tab && isAdmin
        ? [{ value: "Admin" }, { value: tab.label }]
        : [{ value: "Admin" }],
  });

  if (!isAdmin) {
    return (
      <>
        <PageHeader title="Admin" />
        <Text color="fg.muted">{needsAdmin}</Text>
      </>
    );
  }
  if (!tab) {
    return <NotFound />;
  }
  const Body = tabBodies[tab.key];
  return (
    <>
      <PageHeader title="Admin" hideTitle />
      <Box
        as="nav"
        aria-label="Admin pages"
        overflowX="auto"
        borderBottomWidth="1px"
        mb="4"
      >
        <Flex gap="1" minW="max-content">
          {adminTabs.map((t) => (
            <Link
              key={t.key}
              asChild
              px="3"
              py="2"
              whiteSpace="nowrap"
              textDecoration="none"
              color="fg.muted"
              borderBottomWidth="2px"
              borderColor="transparent"
              mb="-1px"
              _hover={{ color: "fg" }}
              css={{
                "&[aria-current=page]": {
                  color: "var(--chakra-colors-fg)",
                  fontWeight: "semibold",
                  borderColor: "currentColor",
                },
              }}
            >
              <NavLink to={`/admin/${t.key}`}>{t.label}</NavLink>
            </Link>
          ))}
        </Flex>
      </Box>
      <Body />
    </>
  );
}
