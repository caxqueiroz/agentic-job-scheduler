import { Box, Flex, Heading, HStack } from "@chakra-ui/react";
import type { ReactNode } from "react";

type Props = {
  title: ReactNode;
  // Shown beside the title, such as a run's status.
  badge?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
};

// PageHeader is the h1 of a page, with an optional badge, actions on the
// right, and content (facts, notes) below.
export function PageHeader({ title, badge, actions, children }: Props) {
  return (
    <Box mb="4">
      <Flex align="center" justify="space-between" gap="3" wrap="wrap">
        <Heading as="h1" size="2xl">
          {title}
          {badge && <> {badge}</>}
        </Heading>
        {actions && <HStack gap="2">{actions}</HStack>}
      </Flex>
      {children}
    </Box>
  );
}
