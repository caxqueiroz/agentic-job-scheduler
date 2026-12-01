import { Box, Flex, Icon, Text } from "@chakra-ui/react";

import { HealthState } from "../gen/ajs/v1/insights_pb";
import { states } from "./health";
import { relativeTime, utcTitle } from "../time";

type Props = {
  label: string;
  detail: string;
  state: HealthState;
  lastOkAt?: Date;
};

// HealthTile is one part of the system and its state. The state is an icon
// and a word, so colour is never the only signal.
export function HealthTile({ label, detail, state, lastOkAt }: Props) {
  const s = states[state] ?? states[HealthState.UNSPECIFIED];
  return (
    <Box borderWidth="1px" rounded="md" p="3" bg="bg.panel" minW="40">
      <Text fontSize="sm" color="fg.muted">
        {label}
      </Text>
      <Flex align="center" gap="1.5" color={`status.${s.palette}.fg`} fontWeight="semibold">
        <Icon as={s.icon} aria-hidden="true" boxSize="4" />
        <span>{s.word}</span>
      </Flex>
      {detail && (
        <Text fontSize="sm" color="fg.muted">
          {detail}
        </Text>
      )}
      {lastOkAt && (
        <Text fontSize="xs" color="fg.muted" title={utcTitle(lastOkAt)}>
          Last OK {relativeTime(lastOkAt, new Date())}
        </Text>
      )}
    </Box>
  );
}
