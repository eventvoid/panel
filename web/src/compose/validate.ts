import { Validator } from "@cfworker/json-schema";
import { isMap, isNode, isScalar, isSeq, LineCounter, parseDocument, type Node } from "yaml";
import { composeSchema, isKnownComposeProperty, pointerParts } from "./schema";

const validator = new Validator(composeSchema, "2020-12", false);

export type ComposeDiagnostic = {
  from: number;
  to: number;
  line: number;
  column: number;
  source: "yaml" | "schema";
  message: string;
};

function yamlRange(root: Node | null, path: string[], key: boolean) {
  let node = root;
  let range = node?.range;
  for (const [index, part] of path.entries()) {
    if (isMap(node)) {
      const pair = node.items.find(({ key }) => isScalar(key) && String(key.value) === part);
      if (!pair) break;
      const child = key && index === path.length - 1 ? pair.key : pair.value;
      node = isNode(child) ? child : null;
      range = node?.range ?? (isScalar(pair.key) ? pair.key.range : undefined) ?? range;
    } else if (isSeq(node)) {
      const child = node.items[Number(part)];
      node = isNode(child) ? child : null;
      range = node?.range ?? range;
    } else {
      break;
    }
  }
  return range ?? [0, 0];
}

const wrappers = new Set([
  "$ref", "properties", "patternProperties", "additionalProperties", "unevaluatedProperties", "allOf", "items",
]);

export function validateCompose(text: string): ComposeDiagnostic[] {
  const lineCounter = new LineCounter();
  const doc = parseDocument(text, { lineCounter, keepSourceTokens: true, prettyErrors: false, merge: true });
  const diagnostic = (range: readonly number[], source: ComposeDiagnostic["source"], message: string): ComposeDiagnostic => {
    const from = Math.min(text.length, range[0]);
    const to = Math.min(text.length, range[1]);
    const { line, col } = lineCounter.linePos(from);
    return { from, to, line: line || 1, column: line ? col : col + 1, source, message };
  };
  if (doc.errors.length) {
    return doc.errors.map(({ pos, message }) => diagnostic(pos, "yaml", message));
  }

  try {
    const { errors } = validator.validate(doc.toJS());
    const diagnostics = errors.flatMap(({ instanceLocation, keyword, error }, index) => {
      if (wrappers.has(keyword)) return [];
      const path = pointerParts(instanceLocation);
      const previous = errors[index - 1]?.keyword;
      const unknown = keyword === "false" && (previous === "additionalProperties" || previous === "unevaluatedProperties");
      const property = path.at(-1);
      if (unknown && previous === "unevaluatedProperties" && property !== undefined
        && isKnownComposeProperty(path.slice(0, -1), property)) return [];
      const message = unknown ? `Unknown property ${JSON.stringify(property)}.` : error;
      return [diagnostic(yamlRange(doc.contents, path, unknown), "schema", message)];
    });
    const unique = new Map(diagnostics.map((item) => [JSON.stringify([item.from, item.to, item.message]), item]));
    return [...unique.values()].sort((a, b) => a.from - b.from);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    return [diagnostic(yamlRange(doc.contents, [], false), "schema", `Could not validate Compose file: ${message}`)];
  }
}
