import { Box, Drawer, Flex, Portal, useBreakpointValue } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";

import { useSession, type Session } from "../useSession";
import { Header } from "./Header";
import { Sidebar } from "./Sidebar";

type Props = { session: Session; children: ReactNode };

export function AppShell({ session, children }: Props) {
  const { signOut } = useSession();
  const [open, setOpen] = useState(false);
  // Below Chakra's md the sidebar is a drawer. The fallback keeps the first
  // render wide, so the desktop layout does not flash.
  const narrow = useBreakpointValue({ base: true, md: false }, { fallback: "md" }) ?? false;
  return (
    <Flex minH="100vh" bg="bg">
      {!narrow && (
        <Box borderEndWidth="1px" bg="bg.panel">
          <Sidebar />
        </Box>
      )}
      <Flex direction="column" flex="1" minW="0">
        <Header namespace={session.namespace} onSignOut={signOut} onOpenMenu={narrow ? () => setOpen(true) : undefined} />
        <Box as="main" flex="1" minW="0" p="4">
          {children}
        </Box>
      </Flex>
      {narrow && (
        <Drawer.Root lazyMount unmountOnExit open={open} onOpenChange={(e) => setOpen(e.open)} placement="start">
          <Portal>
            <Drawer.Backdrop />
            <Drawer.Positioner>
              <Drawer.Content aria-label="Navigation">
                <Drawer.CloseTrigger />
                <Drawer.Body p="0">
                  <Sidebar onNavigate={() => setOpen(false)} />
                </Drawer.Body>
              </Drawer.Content>
            </Drawer.Positioner>
          </Portal>
        </Drawer.Root>
      )}
    </Flex>
  );
}
