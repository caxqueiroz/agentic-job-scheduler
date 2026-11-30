import { Box, Breadcrumb } from "@chakra-ui/react";
import { Fragment } from "react";

import type { Crumb } from "../shell/pageChrome";
import { AppLink } from "./AppLink";

// Crumbs is the trail in the top bar: each crumb is a small muted label over
// a value, the value a link unless it is the current page.
export function Crumbs({ items }: { items: Crumb[] }) {
  if (items.length === 0) {
    return null;
  }
  return (
    <Breadcrumb.Root minW="0">
      <Breadcrumb.List gap="2" flexWrap="nowrap">
        {items.map((c, i) => (
          <Fragment key={`${c.label ?? ""}:${c.value}`}>
            {i > 0 && <Breadcrumb.Separator color="fg.subtle">/</Breadcrumb.Separator>}
            <Breadcrumb.Item minW="0">
              <Box display="flex" flexDirection="column" minW="0" lineHeight="1.2">
                {c.label && (
                  <Box as="span" fontSize="11px" color="fg.muted">
                    {c.label}
                  </Box>
                )}
                <Box as="span" fontSize="sm" truncate title={c.value} maxW="48">
                  {c.to ? <AppLink to={c.to}>{c.value}</AppLink> : c.value}
                </Box>
              </Box>
            </Breadcrumb.Item>
          </Fragment>
        ))}
      </Breadcrumb.List>
    </Breadcrumb.Root>
  );
}
