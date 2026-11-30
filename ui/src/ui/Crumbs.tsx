import { Breadcrumb } from "@chakra-ui/react";
import { Fragment } from "react";

import { AppLink } from "./AppLink";

export type Crumb = { label: string; to: string };

// Crumbs is the trail of parent pages above a detail page's heading.
export function Crumbs({ items }: { items: Crumb[] }) {
  return (
    <Breadcrumb.Root mb="2">
      <Breadcrumb.List>
        {items.map((c, i) => (
          <Fragment key={c.to}>
            {i > 0 && <Breadcrumb.Separator />}
            <Breadcrumb.Item>
              <AppLink to={c.to}>{c.label}</AppLink>
            </Breadcrumb.Item>
          </Fragment>
        ))}
      </Breadcrumb.List>
    </Breadcrumb.Root>
  );
}
