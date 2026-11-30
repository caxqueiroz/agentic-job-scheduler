// Sums the gzip size of the JS and CSS that dist/index.html loads directly
// (script, stylesheet and modulepreload tags; lazy chunks are not counted)
// and fails above the first-load budget. Run after `vite build`.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const BUDGET_BYTES = 500 * 1024;
const dist = join(dirname(fileURLToPath(import.meta.url)), "..", "dist");
const html = readFileSync(join(dist, "index.html"), "utf8");

const files = new Set();
for (const tag of html.match(/<(script|link)\b[^>]*>/g) ?? []) {
  const isScript = tag.startsWith("<script");
  const isCSS = /rel=["']stylesheet["']/.test(tag);
  const isPreload = /rel=["']modulepreload["']/.test(tag);
  if (!isScript && !isCSS && !isPreload) continue;
  const ref = tag.match(/\b(?:src|href)=["']([^"']+)["']/)?.[1];
  if (ref && /\.(m?js|css)$/.test(ref) && !/^https?:/.test(ref)) {
    files.add(ref.replace(/^\//, ""));
  }
}

let total = 0;
for (const f of [...files].sort()) {
  const size = gzipSync(readFileSync(join(dist, f))).length;
  total += size;
  console.log(`${(size / 1024).toFixed(1).padStart(8)} KB  ${f}`);
}
const kb = (total / 1024).toFixed(1);
if (files.size === 0) {
  console.error("no JS or CSS found in dist/index.html");
  process.exit(1);
}
if (total > BUDGET_BYTES) {
  console.error(`first load is ${kb} KB gzip, over the ${BUDGET_BYTES / 1024} KB budget`);
  process.exit(1);
}
console.log(`first load: ${kb} KB gzip (budget ${BUDGET_BYTES / 1024} KB)`);
