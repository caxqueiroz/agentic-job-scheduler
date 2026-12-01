// The stage of a dialog that creates something and shows its secret once:
// the form, a create in flight, or the secret on screen.
export type Stage = "form" | "busy" | "secret";

// dismissProps are the Dialog.Root props that keep such a dialog from losing
// its secret. While a create runs nothing closes it; once the secret shows,
// Escape and an outside click do nothing, so only Done or Close dismiss it.
export function dismissProps(stage: Stage, onClose: () => void) {
  return {
    onOpenChange: (e: { open: boolean }) => {
      if (!e.open && stage !== "busy") onClose();
    },
    closeOnEscape: stage === "form",
    closeOnInteractOutside: stage === "form",
  };
}
