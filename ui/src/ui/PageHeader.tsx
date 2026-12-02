import { Box, Flex, Heading, HStack, VisuallyHidden } from "@chakra-ui/react";
import type { ReactNode } from "react";

type Props = {
  title: ReactNode;
  // Shown beside the title, such as a run's status.
  badge?: ReactNode;
  actions?: ReactNode;
  // For a page whose tab bar is its title: the h1 stays for screen readers.
  hideTitle?: boolean;
  children?: ReactNode;
};

// PageHeader is the h1 of a page, with an optional badge, actions on the
// right, and content (facts, notes) below.
export function PageHeader({ title, badge, actions, hideTitle, children }: Props) {
  return (
    <Box mb={hideTitle && !actions && !children && !badge ? "0" : "3"}>
      {hideTitle ? (
        <>
          <VisuallyHidden>
            <Heading as="h1">{title}</Heading>
          </VisuallyHidden>
          {badge && <Box mb="2">{badge}</Box>}
        </>
      ) : (
        <Flex align="center" justify="space-between" gap="3" wrap="wrap">
          <Heading as="h1" fontSize="18px" lineHeight="24px" fontWeight="600">
            {title}
            {badge && <> {badge}</>}
          </Heading>
          {actions && <HStack gap="2">{actions}</HStack>}
        </Flex>
      )}
      {hideTitle && actions && (
        <HStack gap="2" justify="flex-end">
          {actions}
        </HStack>
      )}
      {children}
    </Box>
  );
}
