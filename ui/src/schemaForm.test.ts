import { describe, expect, it } from "vitest";

import { EXTRA_KEY, fieldsFromSchema, initialValues, inputsFromValues, type Field } from "./schemaForm";

describe("fieldsFromSchema", () => {
  it("maps each type", () => {
    const { fields, extraJson } = fieldsFromSchema({
      type: "object",
      required: ["topic"],
      properties: {
        topic: { type: "string", title: "Topic", description: "What to cover", enum: ["a", "b"] },
        when: { type: "string", format: "date" },
        count: { type: "integer", minimum: 1, maximum: 9, default: 3 },
        ratio: { type: "number" },
        dry: { type: "boolean", default: true },
        sources: { type: "array", items: { type: "string" } },
        nested: { type: "object", properties: { a: { type: "string" } } },
        either: { oneOf: [{ type: "string" }, { type: "integer" }] },
        untyped: {},
      },
      additionalProperties: true,
    });
    const by = Object.fromEntries(fields.map((f) => [f.name, f]));
    expect(by.topic).toMatchObject({ kind: "text", label: "Topic", required: true, description: "What to cover", enum: ["a", "b"] });
    expect(by.when).toMatchObject({ kind: "text", label: "when", required: false, format: "date" });
    expect(by.count).toMatchObject({ kind: "number", integer: true, minimum: 1, maximum: 9, default: 3 });
    expect(by.ratio).toMatchObject({ kind: "number", integer: false });
    expect(by.dry).toMatchObject({ kind: "boolean", default: true });
    expect(by.sources).toMatchObject({ kind: "list", itemKind: "text" });
    expect(by.nested.kind).toBe("json");
    expect(by.either.kind).toBe("json");
    expect(by.untyped.kind).toBe("json");
    expect(extraJson).toBe(true);
  });

  it("gives nothing for no schema", () => {
    expect(fieldsFromSchema(undefined)).toEqual({ fields: [], extraJson: false });
    expect(fieldsFromSchema({ type: "object" })).toEqual({ fields: [], extraJson: false });
  });

  it("is not extraJson when additionalProperties is false", () => {
    expect(fieldsFromSchema({ properties: {}, additionalProperties: false }).extraJson).toBe(false);
  });
});

const f = (over: Partial<Field> & Pick<Field, "kind" | "name">): Field => ({ label: over.name, required: false, ...over }) as Field;

describe("inputsFromValues", () => {
  it("requires required fields", () => {
    const r = inputsFromValues([f({ kind: "text", name: "t", required: true })], { t: "  " });
    expect(r.errors).toEqual({ t: "Required" });
  });

  it("refuses numbers that are not finite decimals", () => {
    const n = f({ kind: "number", name: "n", integer: false });
    for (const bad of ["Infinity", "-Infinity", "1e999", "0x10", "0b1", "NaN", "1,5"]) {
      expect(inputsFromValues([n], { n: bad }).errors.n, bad).toBe("Must be a number");
    }
    expect(inputsFromValues([n], { n: "1e3" }).inputs.n).toBe(1000);
    expect(inputsFromValues([n], { n: "-.5" }).inputs.n).toBe(-0.5);
    const ln = f({ kind: "list", name: "l", itemKind: "number" });
    expect(inputsFromValues([ln], { l: "1\n1e999" }).errors.l).toBe("Every item must be a number");
    expect(inputsFromValues([ln], { l: "1\n0x10" }).errors.l).toBe("Every item must be a number");
  });

  it("checks numbers", () => {
    const n = f({ kind: "number", name: "n", integer: true, minimum: 2, maximum: 5 });
    expect(inputsFromValues([n], { n: "3.5" }).errors.n).toBe("Must be a whole number");
    expect(inputsFromValues([n], { n: "1" }).errors.n).toBe("Must be at least 2");
    expect(inputsFromValues([n], { n: "9" }).errors.n).toBe("Must be at most 5");
    expect(inputsFromValues([n], { n: "x" }).errors.n).toBe("Must be a number");
    expect(inputsFromValues([n], { n: "4" })).toEqual({ inputs: { n: 4 }, errors: {} });
  });

  it("splits lists on newlines and drops blanks", () => {
    const l = f({ kind: "list", name: "l", itemKind: "text" });
    expect(inputsFromValues([l], { l: "a\n\n b \n" }).inputs).toEqual({ l: ["a", "b"] });
    const ln = f({ kind: "list", name: "l", itemKind: "number" });
    expect(inputsFromValues([ln], { l: "1\n2.5" }).inputs).toEqual({ l: [1, 2.5] });
    expect(inputsFromValues([ln], { l: "1\nz" }).errors.l).toBeDefined();
  });

  it("parses JSON fields", () => {
    const j = f({ kind: "json", name: "j" });
    expect(inputsFromValues([j], { j: '{"a":1}' }).inputs).toEqual({ j: { a: 1 } });
    expect(inputsFromValues([j], { j: "{" }).errors.j).toBe("Not valid JSON");
  });

  it("omits optional empty fields and sends a boolean once it has a value", () => {
    const fields = [f({ kind: "text", name: "t" }), f({ kind: "number", name: "n", integer: false }), f({ kind: "boolean", name: "b" })];
    expect(inputsFromValues(fields, { t: "", n: "", b: false })).toEqual({ inputs: { b: false }, errors: {} });
    expect(inputsFromValues(fields, { t: "", n: "", b: true })).toEqual({ inputs: { b: true }, errors: {} });
  });

  it("leaves out an optional boolean with no default until the user touches it", () => {
    const optional = f({ kind: "boolean", name: "dry" });
    const required = f({ kind: "boolean", name: "go", required: true });
    const values = initialValues([optional, required]);
    expect(values).toEqual({ go: false });
    expect(inputsFromValues([optional, required], values)).toEqual({ inputs: { go: false }, errors: {} });
    // Touched, either way, it is sent.
    expect(inputsFromValues([optional], { dry: false }).inputs).toEqual({ dry: false });
    // A schema default counts as a value.
    expect(initialValues([f({ kind: "boolean", name: "dry", default: false })])).toEqual({ dry: false });
  });

  it("merges extra JSON, declared fields win", () => {
    const t = f({ kind: "text", name: "t" });
    expect(inputsFromValues([t], { t: "x", [EXTRA_KEY]: '{"t":"y","z":1}' }).inputs).toEqual({ t: "x", z: 1 });
    expect(inputsFromValues([t], { [EXTRA_KEY]: "[1]" }).errors[EXTRA_KEY]).toBe("Must be a JSON object");
    expect(inputsFromValues([t], { [EXTRA_KEY]: "{" }).errors[EXTRA_KEY]).toBe("Not valid JSON");
  });

  it("initialValues uses defaults", () => {
    expect(
      initialValues([
        f({ kind: "number", name: "n", integer: false, default: 3 }),
        f({ kind: "boolean", name: "b", default: true }),
        f({ kind: "list", name: "l", itemKind: "text", default: ["a", "b"] }),
        f({ kind: "text", name: "t" }),
      ]),
    ).toEqual({ n: "3", b: true, l: "a\nb", t: "" });
  });
});
