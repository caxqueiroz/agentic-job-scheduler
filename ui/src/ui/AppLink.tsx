import { Link } from "@chakra-ui/react";
import type { ReactNode } from "react";
import { Link as RouterLink } from "react-router";

// AppLink is an in-app link in the theme's link style.
export function AppLink({ to, children, mono }: { to: string; children: ReactNode; mono?: boolean }) {
  return (
    <Link asChild fontFamily={mono ? "mono" : undefined}>
      <RouterLink to={to}>{children}</RouterLink>
    </Link>
  );
}
