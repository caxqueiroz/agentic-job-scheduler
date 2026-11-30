// Colours of the navigation rail and top bar, from the Airflow 3.4 design
// reference. Each is a { light, dark } pair; use them as
// bg={{ base: c.light, _dark: c.dark }} (see pair()).
//
// TODO(integrator): Task 2 adds the semantic tokens rail.bg, rail.active,
// brand.solid, brand.tint, card.bg, card.border and link. Switch the shell to
// them once Task 2 merges and delete this file.
export const railColors = {
  railBg: { light: "#E8EEF6", dark: "#0F172A" },
  railActive: { light: "#2B4C7E", dark: "#3B6CB4" },
  // Subtle hover tint on a rail item.
  railHover: { light: "#D5DFEC", dark: "#1E293B" },
  // Light brand tint behind the Search button.
  brandTint: { light: "#DBE6F5", dark: "#1E3A5F" },
  // Text and icons on the rail.
  railFg: { light: "#1E293B", dark: "#CBD5E1" },
  cardBg: { light: "#FFFFFF", dark: "#111827" },
  cardBorder: { light: "#E2E8F0", dark: "#1F2937" },
} as const;

type Pair = { light: string; dark: string };

// pair turns a colour pair into a Chakra responsive-style value.
export function pair(c: Pair): { base: string; _dark: string } {
  return { base: c.light, _dark: c.dark };
}
