// Builds a run-input form from a job's JSON Schema (only the top-level
// properties of an object schema) and turns the form values back into inputs.
import type { JsonObject, JsonValue } from "@bufbuild/protobuf";

export type Field =
  | { kind: "text"; name: string; label: string; required: boolean; description?: string; default?: string; format?: "date" | "date-time" | "email" | "uri"; enum?: string[] }
  | { kind: "number"; name: string; label: string; required: boolean; integer: boolean; description?: string; default?: number; minimum?: number; maximum?: number }
  | { kind: "boolean"; name: string; label: string; required: boolean; description?: string; default?: boolean }
  | { kind: "list"; name: string; label: string; required: boolean; itemKind: "text" | "number"; description?: string; default?: (string | number)[] }
  | { kind: "json"; name: string; label: string; required: boolean; description?: string; default?: unknown };

export type FormValues = Record<string, string | boolean>;

// EXTRA_KEY holds the "Other inputs (JSON)" text in FormValues.
export const EXTRA_KEY = "$extra";

const formats = ["date", "date-time", "email", "uri"] as const;

function isObject(v: unknown): v is JsonObject {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function num(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

function fieldOf(name: string, p: JsonValue, required: boolean): Field {
  const base = { name, required } as const;
  if (!isObject(p)) {
    return { kind: "json", ...base, label: name };
  }
  const label = typeof p.title === "string" && p.title !== "" ? p.title : name;
  const description = typeof p.description === "string" && p.description !== "" ? p.description : undefined;
  const common = { ...base, label, description };
  const type = p.type;
  const dflt = p.default;
  if (type === "string") {
    const f: Field = { kind: "text", ...common };
    if (typeof dflt === "string") f.default = dflt;
    if (Array.isArray(p.enum) && p.enum.length > 0 && p.enum.every((e) => typeof e === "string")) {
      f.enum = p.enum as string[];
    }
    const fmt = formats.find((x) => x === p.format);
    if (fmt) f.format = fmt;
    return f;
  }
  if (type === "integer" || type === "number") {
    const f: Field = { kind: "number", ...common, integer: type === "integer" };
    if (num(dflt) !== undefined) f.default = dflt as number;
    if (num(p.minimum) !== undefined) f.minimum = p.minimum as number;
    if (num(p.maximum) !== undefined) f.maximum = p.maximum as number;
    return f;
  }
  if (type === "boolean") {
    const f: Field = { kind: "boolean", ...common };
    if (typeof dflt === "boolean") f.default = dflt;
    return f;
  }
  if (type === "array" && isObject(p.items) && (p.items.type === "string" || p.items.type === "number" || p.items.type === "integer")) {
    const f: Field = { kind: "list", ...common, itemKind: p.items.type === "string" ? "text" : "number" };
    if (Array.isArray(dflt) && dflt.every((d) => typeof d === "string" || typeof d === "number")) {
      f.default = dflt as (string | number)[];
    }
    return f;
  }
  const f: Field = { kind: "json", ...common };
  if (dflt !== undefined) f.default = dflt;
  return f;
}

// fieldsFromSchema maps each top-level property to a form field. extraJson is
// true when the schema allows properties it does not list.
export function fieldsFromSchema(schema: JsonObject | undefined): { fields: Field[]; extraJson: boolean } {
  if (!schema || !isObject(schema.properties)) {
    return { fields: [], extraJson: false };
  }
  const required = new Set(Array.isArray(schema.required) ? schema.required.filter((r): r is string => typeof r === "string") : []);
  const fields = Object.entries(schema.properties).map(([name, p]) => fieldOf(name, p, required.has(name)));
  const ap = schema.additionalProperties;
  return { fields, extraJson: ap === true || isObject(ap) };
}

function text(v: string | boolean | undefined): string {
  return typeof v === "string" ? v : "";
}

// initialValues are the form values a fresh form starts with: the defaults.
// An optional boolean with no default has no value until the user sets it,
// so an untouched one is not sent as false.
export function initialValues(fields: Field[]): FormValues {
  const out: FormValues = {};
  for (const f of fields) {
    switch (f.kind) {
      case "boolean":
        if (f.default !== undefined || f.required) out[f.name] = f.default ?? false;
        break;
      case "list":
        out[f.name] = (f.default ?? []).join("\n");
        break;
      case "json":
        out[f.name] = f.default === undefined ? "" : JSON.stringify(f.default, null, 2);
        break;
      default:
        out[f.name] = f.default === undefined ? "" : String(f.default);
    }
  }
  return out;
}

function parseJson(s: string): { ok: true; value: JsonValue } | { ok: false } {
  try {
    return { ok: true, value: JSON.parse(s) as JsonValue };
  } catch {
    return { ok: false };
  }
}

const decimal = /^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/;

// parseNumber reads a decimal number. Infinity, 1e999 and the 0x10 style of
// Number() are refused, so only a finite JSON-style number gets through.
function parseNumber(raw: string): number | undefined {
  const t = raw.trim();
  if (!decimal.test(t)) return undefined;
  const n = Number(t);
  return Number.isFinite(n) ? n : undefined;
}

function numberError(f: { integer: boolean; minimum?: number; maximum?: number }, n: number): string | undefined {
  if (f.integer && !Number.isInteger(n)) return "Must be a whole number";
  if (f.minimum !== undefined && n < f.minimum) return `Must be at least ${f.minimum}`;
  if (f.maximum !== undefined && n > f.maximum) return `Must be at most ${f.maximum}`;
  return undefined;
}

// inputsFromValues validates the form values and builds the run inputs.
// Optional fields left empty are omitted; a boolean is sent once it has a
// value (a default, or the user set it).
export function inputsFromValues(fields: Field[], values: FormValues): { inputs: JsonObject; errors: Record<string, string> } {
  const inputs: JsonObject = {};
  const errors: Record<string, string> = {};

  const extra = text(values[EXTRA_KEY]).trim();
  if (extra !== "") {
    const p = parseJson(extra);
    if (!p.ok) errors[EXTRA_KEY] = "Not valid JSON";
    else if (!isObject(p.value)) errors[EXTRA_KEY] = "Must be a JSON object";
    else Object.assign(inputs, p.value);
  }

  for (const f of fields) {
    if (f.kind === "boolean") {
      const v = values[f.name];
      if (typeof v === "boolean") inputs[f.name] = v;
      else if (f.required) inputs[f.name] = false;
      continue;
    }
    const raw = text(values[f.name]);
    if (raw.trim() === "") {
      delete inputs[f.name];
      if (f.required) errors[f.name] = "Required";
      continue;
    }
    switch (f.kind) {
      case "text":
        inputs[f.name] = raw;
        break;
      case "number": {
        const n = parseNumber(raw);
        const err = n === undefined ? "Must be a number" : numberError(f, n);
        if (err || n === undefined) errors[f.name] = err ?? "Must be a number";
        else inputs[f.name] = n;
        break;
      }
      case "list": {
        const items = raw.split("\n").map((s) => s.trim()).filter((s) => s !== "");
        if (f.itemKind === "text") {
          inputs[f.name] = items;
          break;
        }
        const nums = items.map(parseNumber);
        if (nums.some((n) => n === undefined)) errors[f.name] = "Every item must be a number";
        else inputs[f.name] = nums as number[];
        break;
      }
      case "json": {
        const p = parseJson(raw);
        if (p.ok) inputs[f.name] = p.value;
        else errors[f.name] = "Not valid JSON";
        break;
      }
    }
  }
  return { inputs, errors };
}
