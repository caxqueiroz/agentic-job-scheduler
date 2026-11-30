import { Box, Flex, Text } from "@chakra-ui/react";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import type { ReactNode } from "react";

import { none } from "../../format";
import { utcTitle } from "../../time";
import { localStamp } from "./stamp";

// When shows an instant in local time with UTC on hover, or a dash.
export function When({ at, ms }: { at?: Timestamp; ms?: number | null }) {
  const v = ms ?? (at ? timestampMs(at) : null);
  if (v === null || v === undefined) {
    return <>{none}</>;
  }
  const d = new Date(v);
  return (
    <time dateTime={d.toISOString()} title={utcTitle(d)}>
      {localStamp(v)}
    </time>
  );
}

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
