import { Link } from "@chakra-ui/react";
import type { ReactNode } from "react";
import { Link as RouterLink } from "react-router";

import { linkStyle } from "../theme";

// AppLink is an in-app link: the blue accent, underlined (theme.ts linkStyle).
export function AppLink({ to, children, mono }: { to: string; children: ReactNode; mono?: boolean }) {
  return (
    <Link asChild css={linkStyle} fontFamily={mono ? "mono" : undefined}>
      <RouterLink to={to}>{children}</RouterLink>
    </Link>
  );
}
