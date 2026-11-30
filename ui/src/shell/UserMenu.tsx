import { Badge, Box, Flex, Menu, Portal, Text } from "@chakra-ui/react";
import { LuCheck, LuLogOut, LuMonitor, LuMoon, LuSun, LuUser } from "react-icons/lu";

import { Scope } from "../gen/ajs/v1/token_pb";
import { useColorMode, type ColorMode } from "../colorMode";
import { useSession } from "../useSession";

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

// UserMenu is the User item pinned to the bottom of the rail. It opens a menu
// with the namespace, the token's name and scopes, the theme, and Sign out.
export function UserMenu() {
  const { session, signOut } = useSession();
  const { mode, setMode } = useColorMode();
  return (
    <Menu.Root
      positioning={{ placement: "right-end" }}
      onSelect={(d) => {
        if (d.value === "sign-out") {
          signOut();
        } else {
          setMode(d.value.replace("theme-", "") as ColorMode);
        }
      }}
    >
      <Menu.Trigger
        aria-label="User menu"
        display="flex"
        flexDirection="column"
        alignItems="center"
        justifyContent="center"
        gap="1"
        h="16"
        w="full"
        fontSize="12px"
        cursor="pointer"
        _hover={{ bg: { base: "blackAlpha.100", _dark: "whiteAlpha.100" } }}
      >
        <LuUser size={20} aria-hidden />
        <Text as="span">User</Text>
      </Menu.Trigger>
      <Portal>
        <Menu.Positioner>
          <Menu.Content minW="56">
            {session && (
              <Box px="3" py="2" fontSize="sm">
                <Text color="fg.muted" fontSize="11px">
                  Namespace
                </Text>
                <Text fontWeight="semibold" truncate>
                  {session.namespace}
                </Text>
                <Text color="fg.muted" fontSize="11px" mt="2">
                  Token
                </Text>
                <Text truncate>{session.tokenName}</Text>
                <Flex gap="1" wrap="wrap" mt="2" role="group" aria-label="Token scopes">
                  {session.scopes.map((s) => (
                    <Badge key={s} size="sm" variant="subtle">
                      {scopeNames[s] ?? "unknown"}
                    </Badge>
                  ))}
                </Flex>
              </Box>
            )}
            <Menu.Separator />
            {modes.map((m) => (
              <Menu.Item key={m.value} value={`theme-${m.value}`}>
                {m.value === "system" ? <LuMonitor /> : m.value === "dark" ? <LuMoon /> : <LuSun />}
                {m.label}
                {mode === m.value && (
                  <>
                    <Box as="span" ml="auto" aria-hidden display="inline-flex" data-testid="current-theme">
                      <LuCheck />
                    </Box>
                    <Text as="span" srOnly>
                      {" "}
                      (current)
                    </Text>
                  </>
                )}
              </Menu.Item>
            ))}
            <Menu.Separator />
            <Menu.Item value="sign-out">
              <LuLogOut />
              Sign out
            </Menu.Item>
          </Menu.Content>
        </Menu.Positioner>
      </Portal>
    </Menu.Root>
  );
}
