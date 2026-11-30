import { Box } from "@chakra-ui/react";
import { LuCircleAlert, LuCircleCheck, LuCircleX } from "react-icons/lu";

import type { Coverage } from "./calendarCoverage";

const fill = { green: "state.succeeded.solid", amber: "state.retrying.solid", red: "state.failed.solid" } as const;
const icon = { green: LuCircleCheck, amber: LuCircleAlert, red: LuCircleX } as const;

// CoveragePill says how far a calendar's holiday list reaches, in colour and
// words: green, amber (ends within 60 days) or red (no holidays).
export function CoveragePill({ coverage }: { coverage: Coverage }) {
  const Icon = icon[coverage.tone];
  return (
    <Box
      as="span"
      data-testid="coverage"
      data-tone={coverage.tone}
      display="inline-flex"
      alignItems="center"
      gap="1"
      bg={fill[coverage.tone]}
      color="white"
      rounded="full"
      px="2"
      py="0.5"
      fontSize="xs"
      fontWeight="medium"
      whiteSpace="nowrap"
    >
      <Icon aria-hidden size={12} />
      {coverage.text}
    </Box>
  );
}
