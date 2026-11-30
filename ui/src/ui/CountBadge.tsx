import { Box, Icon } from "@chakra-ui/react";

import { statusStyle } from "../theme";

// CountBadge is a solid pill holding a number with the state icon ("✕ 9").
export function CountBadge({ status, count }: { status: string; count: number }) {
  const s = statusStyle(status);
  const unknown = s.state === "unknown";
  return (
    <Box
      as="span"
      role="img"
      aria-label={`${count} ${status}`}
      display="inline-flex"
      alignItems="center"
      gap="1"
      rounded="full"
      px="2"
      py="0.5"
      fontSize="12px"
      fontWeight="semibold"
      lineHeight="16px"
      bg={unknown ? "transparent" : `state.${s.state}.solid`}
      color={unknown ? "fg" : "white"}
      borderWidth={unknown ? "1px" : undefined}
      borderColor={`state.${s.state}.solid`}
    >
      {!unknown && <Icon as={s.icon} aria-hidden="true" boxSize="3" />}
      {count}
    </Box>
  );
}
