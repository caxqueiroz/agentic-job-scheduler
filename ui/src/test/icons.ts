import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { IconType } from "react-icons";
import { LuCircleHelp } from "react-icons/lu";

// iconPaths returns the inner markup (paths, circles) of an icon, to tell
// which icon a badge shows.
export function iconPaths(icon: IconType): string {
  const box = document.createElement("div");
  box.innerHTML = renderToStaticMarkup(createElement(icon));
  return box.querySelector("svg")?.innerHTML ?? "";
}

// unknownIcon is the markup of the icon an unknown status gets.
export const unknownIcon = iconPaths(LuCircleHelp);
