import { Box, Button, Flex, useBreakpointValue } from "@chakra-ui/react";
import { useCallback, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";

type Props = {
  left: ReactNode;
  right: ReactNode;
  // localStorage key of the left pane's width, in percent.
  storageKey: string;
  // The accessible names of the two panes (their landmarks).
  leftLabel: string;
  rightLabel: string;
  defaultLeftPct?: number;
};

const minPct = 20;
const maxPct = 75;
const keyStep = 5;

const clamp = (n: number) => Math.min(maxPct, Math.max(minPct, Math.round(n)));

function readPct(key: string, fallback: number): number {
  try {
    const n = Number(localStorage.getItem(key));
    return Number.isFinite(n) && n > 0 ? clamp(n) : fallback;
  } catch {
    return fallback;
  }
}

function writePct(key: string, n: number) {
  try {
    localStorage.setItem(key, String(n));
  } catch {
    // Storage may be blocked; the width is a convenience.
  }
}

// TwoPane is Airflow's split view: a left pane (a graph or grid) beside the
// details, resizable with a drag handle or the arrow keys, at least 320 px
// wide, its width kept in localStorage. On a phone the panes stack and the
// left pane hides behind a "Show <leftLabel>" toggle.
export function TwoPane({ left, right, storageKey, leftLabel, rightLabel, defaultLeftPct = 40 }: Props) {
  const narrow = useBreakpointValue({ base: true, md: false }, { fallback: "md" }) ?? false;
  const [pct, setPct] = useState(() => readPct(storageKey, clamp(defaultLeftPct)));
  const [showLeft, setShowLeft] = useState(false);
  const box = useRef<HTMLDivElement>(null);

  const set = useCallback(
    (n: number) => {
      const v = clamp(n);
      setPct(v);
      writePct(storageKey, v);
    },
    [storageKey],
  );

  const onKey = (e: KeyboardEvent) => {
    if (e.key === "ArrowLeft") set(pct - keyStep);
    else if (e.key === "ArrowRight") set(pct + keyStep);
    else return;
    e.preventDefault();
  };
  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    const el = box.current;
    if (!el) return;
    e.currentTarget.setPointerCapture?.(e.pointerId);
    const rect = el.getBoundingClientRect();
    const move = (ev: globalThis.PointerEvent) => {
      if (rect.width > 0) set(((ev.clientX - rect.left) / rect.width) * 100);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  if (narrow) {
    return (
      <Flex direction="column" gap="3" minW="0">
        <Button size="sm" variant="outline" alignSelf="flex-start" aria-expanded={showLeft} onClick={() => setShowLeft((v) => !v)}>
          {showLeft ? `Hide ${leftLabel}` : `Show ${leftLabel}`}
        </Button>
        {showLeft && (
          <Box as="section" aria-label={leftLabel} minW="0">
            {left}
          </Box>
        )}
        <Box as="section" aria-label={rightLabel} minW="0">
          {right}
        </Box>
      </Flex>
    );
  }
  return (
    <Flex ref={box} align="stretch" minW="0" gap="0">
      <Box as="section" aria-label={leftLabel} flexShrink={0} minW="320px" style={{ width: `${pct}%` }} pe="3" overflow="hidden">
        {left}
      </Box>
      <Box
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize panes"
        aria-valuenow={pct}
        aria-valuemin={minPct}
        aria-valuemax={maxPct}
        tabIndex={0}
        onKeyDown={onKey}
        onPointerDown={onPointerDown}
        w="6px"
        flexShrink={0}
        cursor="col-resize"
        borderStartWidth="1px"
        borderColor="card.border"
        _hover={{ bg: "brand.tint" }}
        _focusVisible={{ outline: "2px solid", outlineColor: "brand.solid" }}
      />
      <Box as="section" aria-label={rightLabel} flex="1" minW="0" ps="3">
        {right}
      </Box>
    </Flex>
  );
}
