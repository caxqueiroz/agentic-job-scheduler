import { Box, Button, Flex } from "@chakra-ui/react";
import { useCallback, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { LuChevronDown, LuChevronUp } from "react-icons/lu";

type Props = {
  left: ReactNode;
  right: ReactNode;
  // The width of the left pane is kept in localStorage under this key.
  storageKey: string;
  // The names of the two landmarks. leftLabel also names the phone toggle
  // ("Show <leftLabel>").
  leftLabel: string;
  rightLabel: string;
  // The left pane's width before it is dragged; default 40.
  defaultLeftPct?: number;
};

const minLeft = 320;
const minRight = 320;
const step = 16;

const keyOf = (storageKey: string) => `twopane:${storageKey}`;

function readWidth(storageKey: string): number | null {
  try {
    const n = Number(localStorage.getItem(keyOf(storageKey)));
    return Number.isFinite(n) && n >= minLeft ? n : null;
  } catch {
    return null;
  }
}

function writeWidth(storageKey: string, w: number) {
  try {
    localStorage.setItem(keyOf(storageKey), String(Math.round(w)));
  } catch {
    // Storage can be blocked; the width then lasts until the page closes.
  }
}

// TwoPane is a resizable left and right pane (Airflow's Dag page). The left
// is at least 320 px wide; its width is kept in localStorage. Below the md
// breakpoint the panes stack and the left one sits behind a toggle.
export function TwoPane({ left, right, storageKey, leftLabel, rightLabel, defaultLeftPct = 40 }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState<number | null>(() => readWidth(storageKey));
  const [open, setOpen] = useState(false);
  const drag = useRef<{ startX: number; startWidth: number } | null>(null);

  const total = () => box.current?.getBoundingClientRect().width ?? 0;
  const current = () => {
    if (width !== null) return width;
    const leftEl = box.current?.firstElementChild as HTMLElement | null;
    return leftEl?.getBoundingClientRect().width || (total() * defaultLeftPct) / 100;
  };
  const clamp = useCallback((w: number) => Math.max(minLeft, Math.min(w, total() - minRight)), []);

  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    drag.current = { startX: e.clientX, startWidth: current() };
    e.currentTarget.setPointerCapture?.(e.pointerId);
  };
  const onPointerMove = (e: PointerEvent<HTMLDivElement>) => {
    if (!drag.current) return;
    setWidth(clamp(drag.current.startWidth + e.clientX - drag.current.startX));
  };
  const onPointerUp = (e: PointerEvent<HTMLDivElement>) => {
    if (!drag.current) return;
    const w = clamp(drag.current.startWidth + e.clientX - drag.current.startX);
    drag.current = null;
    setWidth(w);
    writeWidth(storageKey, w);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    const w = clamp(current() + (e.key === "ArrowRight" ? step : -step));
    setWidth(w);
    writeWidth(storageKey, w);
  };

  const basis = width === null ? `${defaultLeftPct}%` : `${width}px`;
  return (
    <Flex ref={box} direction={{ base: "column", md: "row" }} align="stretch" gap={{ base: "3", md: "0" }} minW="0">
      <Button
        display={{ base: "inline-flex", md: "none" }}
        alignSelf="flex-start"
        order={-1}
        size="sm"
        variant="outline"
        aria-label={`${open ? "Hide" : "Show"} ${leftLabel}`}
        aria-expanded={open}
        aria-controls="two-pane-left"
        onClick={() => setOpen(!open)}
      >
        {open ? <LuChevronUp aria-hidden /> : <LuChevronDown aria-hidden />}
        {open ? "Hide" : "Show"} {leftLabel}
      </Button>
      <Box
        as="section"
        id="two-pane-left"
        aria-label={leftLabel}
        display={{ base: open ? "block" : "none", md: "block" }}
        flex={{ base: "none", md: `0 0 ${basis}` }}
        minW={{ base: "0", md: `${minLeft}px` }}
        maxW={{ base: "full", md: `calc(100% - ${minRight}px)` }}
        overflow="hidden"
        pe={{ md: "3" }}
      >
        {left}
      </Box>
      <Box
        role="separator"
        aria-label="Resize panes"
        aria-orientation="vertical"
        aria-valuenow={width ?? undefined}
        aria-valuemin={minLeft}
        tabIndex={0}
        display={{ base: "none", md: "block" }}
        flex="0 0 6px"
        mx="-1"
        cursor="col-resize"
        touchAction="none"
        rounded="full"
        borderStartWidth="1px"
        borderColor="card.border"
        _hover={{ bg: "brand.tint" }}
        _focusVisible={{ bg: "brand.tint", outline: "2px solid", outlineColor: "link" }}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onKeyDown={onKeyDown}
      />
      <Box as="section" aria-label={rightLabel} flex="1 1 0" minW="0" ps={{ md: "3" }}>
        {right}
      </Box>
    </Flex>
  );
}
