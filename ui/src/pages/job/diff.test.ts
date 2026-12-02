import { describe, expect, it } from "vitest";

import { diffLines, formatSpec } from "./diff";

describe("formatSpec", () => {
  it("pretty-prints with sorted keys, recursively", () => {
    const out = formatSpec('{"b":1,"a":{"d":[{"z":1,"y":2}],"c":null}}');
    expect(out).toBe(
      [
        "{",
        '  "a": {',
        '    "c": null,',
        '    "d": [',
        "      {",
        '        "y": 2,',
        '        "z": 1',
        "      }",
        "    ]",
        "  },",
        '  "b": 1',
        "}",
      ].join("\n"),
    );
  });
  it("returns text that does not parse unchanged", () => {
    expect(formatSpec("{not json")).toBe("{not json");
  });
});

describe("diffLines", () => {
  const kinds = (a: string[], b: string[]) =>
    diffLines(a, b)?.map((r) => r.kind);
  it.each([
    ["identical", ["a", "b"], ["a", "b"], ["same", "same"]],
    ["inserted line", ["a", "c"], ["a", "b", "c"], ["same", "added", "same"]],
    ["removed line", ["a", "b", "c"], ["a", "c"], ["same", "removed", "same"]],
    [
      "edited line",
      ["a", "b", "c"],
      ["a", "x", "c"],
      ["same", "changed", "same"],
    ],
    ["empty to some", [], ["a"], ["added"]],
  ])("%s", (_n, a, b, want) => {
    expect(kinds(a, b)).toEqual(want);
  });

  it("pairs a removed run with an added run and keeps the rest", () => {
    expect(kinds(["a", "b", "c"], ["x", "y", "z", "w"])).toEqual([
      "changed",
      "changed",
      "changed",
      "added",
    ]);
  });

  it("handles repeated lines with a minimal diff", () => {
    const rows = diffLines(["a", "a", "b"], ["a", "b", "a"]) ?? [];
    expect(rows.filter((r) => r.kind === "same")).toHaveLength(2);
    expect(rows.filter((r) => r.kind !== "same")).toHaveLength(2);
    expect(rows.flatMap((r) => (r.left ? [r.left.text] : []))).toEqual([
      "a",
      "a",
      "b",
    ]);
    expect(rows.flatMap((r) => (r.right ? [r.right.text] : []))).toEqual([
      "a",
      "b",
      "a",
    ]);
  });

  it("reports everything removed", () => {
    expect(diffLines(["a"], [])).toEqual([
      { kind: "removed", left: { n: 1, text: "a" } },
    ]);
  });

  it("keeps two separate changed runs apart", () => {
    expect(
      kinds(
        ["a", "b", "c", "d", "e", "f"],
        ["a", "x", "c", "d", "y", "z", "f"],
      ),
    ).toEqual(["same", "changed", "same", "same", "changed", "added", "same"]);
  });

  it("numbers lines on each side", () => {
    const rows = diffLines(["a", "b"], ["a", "x", "y"]) ?? [];
    expect(rows[1]).toEqual({
      kind: "changed",
      left: { n: 2, text: "b" },
      right: { n: 2, text: "x" },
    });
    expect(rows[2]).toEqual({ kind: "added", right: { n: 3, text: "y" } });
  });

  it("refuses more than 5000 lines on a side", () => {
    const big = Array.from({ length: 5001 }, (_, i) => String(i));
    expect(diffLines(big, [])).toBeNull();
    expect(diffLines([], big)).toBeNull();
    expect(diffLines(big.slice(1), big.slice(1))).not.toBeNull();
  });
});
