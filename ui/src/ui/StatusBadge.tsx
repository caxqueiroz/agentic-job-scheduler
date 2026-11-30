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

// One is a single badge: the style of status, or of over, with the text of
// text (the status itself by default).
function One({ status, text, over }: { status: string; text?: string; over?: Override }) {
  const style = statusStyle(status);
  const palette = over ? over.palette : style.palette;
  const icon = over ? over.icon : style.icon;
  return (
    <Badge
      className="badge"
      variant="outline"
      size="md"
      gap="1"
      color={`status.${palette}.fg`}
      bg={`status.${palette}.bg`}
      borderColor={`status.${palette}.border`}
      borderWidth="1px"
    >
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
