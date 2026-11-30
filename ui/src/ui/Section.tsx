import { Box, DataList, Heading } from "@chakra-ui/react";
import type { ReactNode } from "react";

// Section is a titled panel of a detail page.
export function Section({ title, children, id }: { title: string; children: ReactNode; id?: string }) {
  return (
    <Box as="section" id={id} borderWidth="1px" rounded="md" p="4" mb="4" minW="0">
      <Heading as="h2" size="md" mb="3">
        {title}
      </Heading>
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
