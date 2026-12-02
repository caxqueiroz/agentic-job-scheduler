import { Box, Icon } from "@chakra-ui/react";

import { statusStyle } from "../theme";

// StateIcon is a filled circle in the state colour with a white icon, for
// beside a timestamp. Its accessible name is the status. An unknown state is
// an empty outline circle.
export function StateIcon({ status, size = 16 }: { status: string; size?: number }) {
  const s = statusStyle(status);
  const unknown = s.state === "unknown";
  return (
    <Box
      role="img"
      aria-label={status}
      title={status}
      display="inline-flex"
      alignItems="center"
      justifyContent="center"
      flexShrink={0}
      verticalAlign="middle"
      rounded="full"
      color="white"
      boxSize={`${size}px`}
      bg={unknown ? "transparent" : `state.${s.state}.solid`}
      borderWidth={unknown ? "1px" : undefined}
      borderColor={`state.${s.state}.solid`}
    >
      {!unknown && <Icon as={s.icon} aria-hidden="true" boxSize={`${Math.round(size * 0.65)}px`} />}
    </Box>
  );
}
