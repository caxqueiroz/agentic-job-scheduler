import { Button, Flex, IconButton, Menu, Portal, Spacer, Text } from "@chakra-ui/react";
import { LuLogOut, LuMenu, LuMonitor, LuMoon, LuSearch, LuSun } from "react-icons/lu";

import { useColorMode, type ColorMode } from "../colorMode";
import { isMac } from "./shortcut";

const modes: { value: ColorMode; label: string }[] = [
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
  { value: "system", label: "System" },
];

type Props = {
  namespace: string;
  onSignOut: () => void;
  // Set on narrow screens, where the sidebar is a drawer.
  onOpenMenu?: () => void;
  onSearch: () => void;
};

export function Header({ namespace, onSignOut, onOpenMenu, onSearch }: Props) {
  const { mode, resolved, setMode } = useColorMode();
  return (
    <Flex as="header" align="center" gap="3" px="4" py="2" borderBottomWidth="1px" bg="bg.panel">
      {onOpenMenu && (
        <IconButton aria-label="Menu" variant="ghost" onClick={onOpenMenu}>
          <LuMenu />
        </IconButton>
      )}
      <Text title="Namespace of your token" fontSize="sm" color="fg.muted" truncate>
        Namespace: <strong>{namespace}</strong>
      </Text>
      <Spacer />
      <Button variant="outline" size="sm" onClick={onSearch} aria-label={`Search (${isMac() ? "⌘K" : "Ctrl K"})`}>
        <LuSearch /> Search
      </Button>
      <Menu.Root onSelect={(d) => setMode(d.value as ColorMode)}>
        <Menu.Trigger asChild>
          <IconButton aria-label="Theme" variant="ghost" size="sm">
            {resolved === "dark" ? <LuMoon /> : <LuSun />}
          </IconButton>
        </Menu.Trigger>
        <Portal>
          <Menu.Positioner>
            <Menu.Content>
              {modes.map((m) => (
                <Menu.Item key={m.value} value={m.value}>
                  {m.value === "system" ? <LuMonitor /> : m.value === "dark" ? <LuMoon /> : <LuSun />}
                  {m.label}
                  {mode === m.value && <Text as="span" srOnly> (current)</Text>}
                </Menu.Item>
              ))}
            </Menu.Content>
          </Menu.Positioner>
        </Portal>
      </Menu.Root>
      <Button variant="ghost" size="sm" onClick={onSignOut}>
        <LuLogOut /> Sign out
      </Button>
    </Flex>
  );
}
