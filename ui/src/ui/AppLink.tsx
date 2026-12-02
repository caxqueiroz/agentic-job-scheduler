import { Link } from "@chakra-ui/react";
import type { ReactNode } from "react";
import { Link as RouterLink } from "react-router";

import { linkStyle } from "../theme";

// AppLink is an in-app link: the blue accent, underlined (theme.ts linkStyle).
// label sets both the accessible name and the hover title; fill makes the
// link fill its box and drops the underline, for a link that is a graphic.
type Props = { to: string; children: ReactNode; mono?: boolean; label?: string; fill?: boolean };

export function AppLink({ to, children, mono, label, fill }: Props) {
  return (
    <Link
      asChild
      css={linkStyle}
      fontFamily={mono ? "mono" : undefined}
      {...(fill ? { w: "full", h: "full", display: "flex", alignItems: "flex-end", textDecoration: "none" } : {})}
    >
      <RouterLink to={to} aria-label={label} title={label}>
        {children}
      </RouterLink>
    </Link>
  );
}
