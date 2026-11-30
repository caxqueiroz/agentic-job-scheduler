import { Button, Flex, IconButton, Spacer } from "@chakra-ui/react";
import { LuMenu, LuSearch } from "react-icons/lu";

import { Crumbs } from "../ui/Crumbs";
import { usePageChromeState } from "./pageChrome";
import { pair, railColors as c } from "./railColors";
import { isMac } from "./shortcut";

type Props = {
  // Set on narrow screens, where the rail is a drawer.
  onOpenMenu?: () => void;
  onSearch: () => void;
};

// Header is the 56 px top bar: the page's crumbs on the left, then Search and
// the page's primary action on the right.
export function Header({ onOpenMenu, onSearch }: Props) {
  const { crumbs, actions } = usePageChromeState();
  const key = isMac() ? "⌘K" : "Ctrl K";
  return (
    <Flex as="header" align="center" gap="3" px="4" minH="14" borderBottomWidth="1px" bg={pair(c.cardBg)} borderColor={pair(c.cardBorder)}>
      {onOpenMenu && (
        <IconButton aria-label="Menu" variant="ghost" onClick={onOpenMenu}>
          <LuMenu />
        </IconButton>
      )}
      <Crumbs items={crumbs} />
      <Spacer />
      <Button size="sm" variant="ghost" bg={pair(c.brandTint)} onClick={onSearch} aria-label={`Search (${key})`}>
        <LuSearch /> Search {key}
      </Button>
      {actions}
    </Flex>
  );
}
