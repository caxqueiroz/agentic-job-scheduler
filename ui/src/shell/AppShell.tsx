import { Box, CloseButton, Drawer, Flex, Portal, useBreakpointValue } from "@chakra-ui/react";
import { useEffect, useState, type ReactNode } from "react";

import { useSession, type Session } from "../useSession";
import { CommandPalette } from "./CommandPalette";
import { Header } from "./Header";
import { isPaletteShortcut } from "./shortcut";
import { Sidebar } from "./Sidebar";

type Props = { session: Session; children: ReactNode };

export function AppShell({ session, children }: Props) {
  const { signOut } = useSession();
  const [open, setOpen] = useState(false);
  const [searching, setSearching] = useState(false);
  // Meta+K and Ctrl+K open the palette from anywhere, also from a text field.
  // A plain k is never a shortcut.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (isPaletteShortcut(e)) {
        e.preventDefault();
        setSearching(true);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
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
        <Header namespace={session.namespace} tokenName={session.tokenName} scopes={session.scopes} onSignOut={signOut} onOpenMenu={narrow ? () => setOpen(true) : undefined} onSearch={() => setSearching(true)} />
        <Box as="main" flex="1" minW="0" p="4">
          {children}
        </Box>
      </Flex>
      <CommandPalette open={searching} onOpenChange={setSearching} />
      {narrow && (
        <Drawer.Root lazyMount unmountOnExit open={open} onOpenChange={(e) => setOpen(e.open)} placement="start">
          <Portal>
            <Drawer.Backdrop />
            <Drawer.Positioner>
              <Drawer.Content aria-label="Navigation">
                <Drawer.CloseTrigger asChild>
                  <CloseButton aria-label="Close menu" />
                </Drawer.CloseTrigger>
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
