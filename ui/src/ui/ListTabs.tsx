import { Flex } from "@chakra-ui/react";
import { Link as RouterLink } from "react-router";

const tabs = [
  { to: "/jobs", label: "Jobs" },
  { to: "/runs", label: "Runs" },
];

// ListTabs is the "Jobs | Runs" tab bar at the top of the two list pages.
// The tabs are links; they carry the tab role so the rail's links keep their
// names to themselves.
export function ListTabs({ current }: { current: "Jobs" | "Runs" }) {
  return (
    <Flex role="tablist" aria-label="Lists" gap="1" mb="3" borderBottomWidth="1px" borderColor="card.border">
      {tabs.map((t) => {
        const on = t.label === current;
        return (
          <RouterLink
            key={t.to}
            to={t.to}
            role="tab"
            aria-selected={on}
            aria-current={on ? "page" : undefined}
            style={{
              padding: "6px 12px",
              fontSize: "14px",
              fontWeight: on ? 600 : 400,
              marginBottom: "-1px",
              borderBottom: on ? "2px solid var(--chakra-colors-link)" : "2px solid transparent",
              color: on ? "var(--chakra-colors-link)" : "var(--chakra-colors-fg-muted)",
            }}
          >
            {t.label}
          </RouterLink>
        );
      })}
    </Flex>
  );
}
