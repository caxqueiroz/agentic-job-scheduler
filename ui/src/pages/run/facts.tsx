import { Box, Flex, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";

// FactsRow is Airflow's row of facts in a details header: each a small muted
// label over its value, wrapping on narrow screens.
export function FactsRow({ items }: { items: [string, ReactNode][] }) {
  return (
    <Flex as="dl" wrap="wrap" columnGap="6" rowGap="2" mt="3" fontSize="13px">
      {items.map(([k, v]) => (
        <Box key={k} minW="0">
          <Text as="dt" fontSize="11px" color="fg.muted" fontWeight="medium">
            {k}
          </Text>
          <Box as="dd" overflowWrap="anywhere">
            {v}
          </Box>
        </Box>
      ))}
    </Flex>
  );
}
