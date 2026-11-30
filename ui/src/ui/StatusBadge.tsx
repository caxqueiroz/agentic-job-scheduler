import { Badge, Icon } from "@chakra-ui/react";

import { statusStyle, type StatusPalette } from "../theme";

type Props = {
  status: string;
  // The "late by …" text of lateText, shown as a second badge.
  late?: string | null;
  // Overrides the palette of the status, for a label that is not a status
  // (a failure class, "reused").
  palette?: StatusPalette;
};

// One is a single badge: the style of status, the text of text (the status
// itself by default).
function One({ status, text, palette: over }: { status: string; text?: string; palette?: StatusPalette }) {
  const style = statusStyle(status);
  const { icon, label } = style;
  const palette = over ?? style.palette;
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
      <Icon as={icon} aria-hidden="true" boxSize="3.5" />
      {text ?? label}
    </Badge>
  );
}

// StatusBadge shows a status with its icon, so colour is never the only
// signal. late adds the "late by …" badge beside it.
export function StatusBadge({ status, late, palette }: Props) {
  return (
    <>
      <One status={status} palette={palette} />
      {late && (
        <>
          {" "}
          <One status="late" text={late} />
        </>
      )}
    </>
  );
}
