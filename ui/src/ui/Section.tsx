import { Box, DataList, Flex, Heading } from "@chakra-ui/react";
import type { ReactNode } from "react";

// Section is a titled panel of a detail page.
// actions, when given, sit beside the title.
export function Section({ title, children, id, actions }: { title: string; children: ReactNode; id?: string; actions?: ReactNode }) {
  const heading = (
    <Heading as="h2" size="md" mb={actions ? "0" : "3"}>
      {title}
    </Heading>
  );
  return (
    <Box as="section" id={id} borderWidth="1px" rounded="md" p="4" mb="4" minW="0">
      {actions ? (
        <Flex justify="space-between" align="center" gap="3" wrap="wrap" mb="3">
          {heading}
          {actions}
        </Flex>
      ) : (
        heading
      )}
      {children}
    </Box>
  );
}

// Facts renders label/value pairs.
export function Facts({ items }: { items: [string, ReactNode][] }) {
  return (
    <DataList.Root orientation="horizontal" gap="2">
      {items.map(([k, v]) => (
        <DataList.Item key={k}>
          <DataList.ItemLabel>{k}</DataList.ItemLabel>
          <DataList.ItemValue display="block" overflowWrap="anywhere">{v}</DataList.ItemValue>
        </DataList.Item>
      ))}
    </DataList.Root>
  );
}
