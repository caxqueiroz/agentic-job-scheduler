import { Badge, Button, Flex, IconButton, Menu, Portal, Spacer, Text } from "@chakra-ui/react";
import { LuLogOut, LuMenu, LuMonitor, LuMoon, LuSearch, LuSun } from "react-icons/lu";

import { Scope } from "../gen/ajs/v1/token_pb";
import { useColorMode, type ColorMode } from "../colorMode";
import { isMac } from "./shortcut";

const modes: { value: ColorMode; label: string }[] = [
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
  { value: "system", label: "System" },
];

const scopeNames: Record<Scope, string> = {
  [Scope.UNSPECIFIED]: "unknown",
  [Scope.READ]: "read",
  [Scope.RUN]: "run",
  [Scope.APPROVE]: "approve",
  [Scope.ADMIN]: "admin",
};

type Props = {
  namespace: string;
  tokenName: string;
  scopes: readonly Scope[];
  onSignOut: () => void;
  // Set on narrow screens, where the sidebar is a drawer.
  onOpenMenu?: () => void;
  onSearch: () => void;
};

export function Header({ namespace, tokenName, scopes, onSignOut, onOpenMenu, onSearch }: Props) {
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
      <Text title="Name of your token" fontSize="sm" truncate display={{ base: "none", md: "block" }}>
        {tokenName}
      </Text>
      <Flex gap="1" wrap="wrap" aria-label="Token scopes" display={{ base: "none", md: "flex" }}>
        {scopes.map((s) => (
          <Badge key={s} size="sm" variant="subtle">
            {scopeNames[s] ?? "unknown"}
          </Badge>
        ))}
      </Flex>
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
