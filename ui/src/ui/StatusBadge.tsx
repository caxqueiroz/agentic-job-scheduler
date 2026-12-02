import { Badge, Icon } from "@chakra-ui/react";
import type { IconType } from "react-icons";

import { statusStyle, type StatusPalette } from "../theme";

// A label that is not a status (a failure class, "reused") brings its own
// palette and icon (null for none), so it never shows the unknown-status icon.
type Override = { palette: StatusPalette; icon: IconType | null };

type Props = {
  status: string;
  // The "late by …" text of lateText, shown as a second badge.
  late?: string | null;
} & (Override | { palette?: undefined; icon?: undefined });

// One is a single solid pill: the state colour of status (or the palette
// of over) with white text and icon, and the text of text (the status by
// default). An unknown status is an outline pill.
function One({ status, text, over }: { status: string; text?: string; over?: Override }) {
  const style = statusStyle(status);
  const icon = over ? over.icon : style.icon;
  const outline = !over && style.state === "unknown";
  const fill = over
    ? { colorPalette: over.palette, bg: "colorPalette.solid", color: "colorPalette.contrast" }
    : outline
      ? { bg: "transparent", color: "fg", borderWidth: "1px", borderColor: `state.${style.state}.solid` }
      : { bg: `state.${style.state}.solid`, color: "white" };
  return (
    <Badge className="badge" variant="solid" size="md" gap="1" rounded="full" px="2" py="0.5" fontSize="12px" {...fill}>
      {icon && <Icon as={icon} aria-hidden="true" boxSize="3.5" />}
      {text ?? style.label}
    </Badge>
  );
}

// StatusBadge shows a status with its icon, so colour is never the only
// signal. late adds the "late by …" badge beside it.
export function StatusBadge({ status, late, palette, icon }: Props) {
  return (
    <>
      <One status={status} over={palette ? { palette, icon: icon ?? null } : undefined} />
      {late && (
        <>
          {" "}
          <One status="late" text={late} />
        </>
      )}
    </>
  );
}
