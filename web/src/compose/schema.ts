import type { Schema } from "@cfworker/json-schema";
import { isMap, isPair, isScalar, isSeq, parseDocument, stringify, visit } from "yaml";
import spec from "./compose-spec.json";

export const composeSchema: Schema = spec as Schema;

export function pointerParts(pointer: string): string[] {
  return pointer.split("/").slice(1).map((part) => decodeURIComponent(part).replace(/~1/g, "/").replace(/~0/g, "~"));
}

type Path = (string | number)[];

function* expand(schema: Schema | boolean | undefined, seen = new Set<Schema>()): Generator<Schema> {
  if (!schema || typeof schema !== "object" || seen.has(schema)) return;
  seen.add(schema);
  yield schema;
  if (schema.$ref?.startsWith("#/$defs/")) {
    const [name] = pointerParts(schema.$ref).slice(1);
    yield* expand(composeSchema.$defs[name], seen);
  }
  for (const branch of [...(schema.allOf ?? []), ...(schema.oneOf ?? []), ...(schema.anyOf ?? [])]) {
    yield* expand(branch, seen);
  }
}

function matchingProperties(schema: Schema, key: string) {
  const matches = Object.entries(schema.patternProperties ?? {})
    .filter(([pattern]) => new RegExp(pattern, "u").test(key))
    .map(([, child]) => child);
  if (schema.properties && Object.hasOwn(schema.properties, key)) matches.push(schema.properties[key]);
  return matches;
}

function schemasAt(path: Path): Schema[] {
  return path.reduce<Schema[]>((schemas, key) => schemas.flatMap((schema) => {
    const candidates = typeof key === "string" ? matchingProperties(schema, key) : [];
    if (typeof key === "string" && !candidates.length) candidates.push(schema.additionalProperties ?? false);
    if (typeof key === "number" || /^(0|[1-9][0-9]*)$/.test(key)) {
      const index = Number(key);
      const { items, prefixItems } = schema;
      candidates.push(prefixItems?.[index] ?? (Array.isArray(items) ? items[index] : items) ?? false);
    }
    return candidates.flatMap((child) => [...expand(child)]);
  }), [...expand(composeSchema)]);
}

export function isKnownComposeProperty(path: Path, key: string): boolean {
  return schemasAt(path).some((schema) => matchingProperties(schema, key).length > 0);
}

type CompletionSlot = { path: Path; kind: "key" | "inlineValue" | "value"; hasColon: boolean };
const marker = "__panel_compose_completion__";

function findSlot(text: string, offset: number): CompletionSlot | undefined {
  let slot: CompletionSlot | undefined;
  visit(parseDocument(text, { keepSourceTokens: true }), {
    Scalar(key, node, ancestors) {
      if (node.value !== marker || node.range?.[0] !== offset) return;
      const path: Path = [];
      for (const [index, ancestor] of ancestors.entries()) {
        if (isPair(ancestor) && isScalar(ancestor.key) && !(key === "key" && ancestor.key === node)) {
          path.push(String(ancestor.key.value));
        }
        if (isSeq(ancestor)) path.push(ancestor.items.indexOf(ancestors[index + 1] ?? node));
      }

      const pair = ancestors.at(-1);
      const map = ancestors.at(-2);
      const separator = isPair(pair) ? pair.srcToken?.sep : undefined;
      const inline = separator && (isMap(map) && map.flow || !separator.some((token) => token.type === "newline"));
      slot = {
        path,
        kind: key === "key" ? "key" : inline ? "inlineValue" : "value",
        hasColon: !!separator?.some((token) => token.type === "map-value-ind"),
      };
      return visit.BREAK;
    },
  });
  return slot;
}

export function completeCompose(text: string, cursor: number) {
  const from = cursor - (text.slice(0, cursor).match(/[\w.+-]+$/)?.[0].length ?? 0);
  const to = cursor + (text.slice(cursor).match(/^[\w.+-]+/)?.[0].length ?? 0);
  const before = text.slice(0, from);
  const after = text.slice(to);
  const space = before.endsWith(":") ? " " : "";
  const slot = findSlot(before + space + marker + after, from + space.length);
  const keySlot = slot?.kind === "key" ? slot
    : slot?.kind === "inlineValue" ? undefined
    : findSlot(before + space + marker + ": " + after, from + space.length);

  if (keySlot?.kind === "key") {
    const keys = new Set(schemasAt(keySlot.path).flatMap((schema) => Object.keys(schema.properties ?? {})));
    if (keys.size) {
      const suffix = slot?.kind === "key" && slot.hasColon ? "" : ": ";
      return { from, to, options: [...keys].map((label) => ({ label, apply: label + suffix, type: "property" })) };
    }
  }

  if (slot && slot.kind !== "key") {
    const values = new Set(schemasAt(slot.path).flatMap((schema) => [
      ...(schema.enum ?? []),
      ...([schema.type].flat().includes("boolean") ? [true, false] : []),
    ]));
    if (values.size) {
      return {
        from, to,
        options: [...values].map((value) => ({
          label: String(value),
          apply: space + stringify(value, { flow: true }).trimEnd(),
          type: "constant",
        })),
      };
    }
  }
  return null;
}
