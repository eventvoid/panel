import { invertedEffects } from "@codemirror/commands";
import { yaml } from "@codemirror/lang-yaml";
import { indentService, indentUnit, syntaxTree } from "@codemirror/language";
import { type ChangeDesc, EditorState, type Extension, MapMode, StateEffect, StateField } from "@codemirror/state";

const yamlIndent = indentService.of((context, position) => {
  const line = context.lineAt(position, -1);
  const tree = syntaxTree(context.state);
  let end = line.from + line.text.trimEnd().length;
  let token = tree.resolveInner(end, -1);
  if (token.name === "Comment") {
    end = line.from + line.text.slice(0, token.from - line.from).trimEnd().length;
    token = tree.resolveInner(end, -1);
  }
  const pair = token.parent;
  if (end > line.from && token.name === ":" && pair?.parent?.name === "BlockMapping") {
    return context.column(pair.from) + context.unit;
  }
});

type Exceptions = ReadonlyMap<number, string>;

const restoreBreaks = StateEffect.define<Exceptions>({
  map(breaks, changes) {
    return mapBreaks(breaks, changes);
  },
});

function mapBreaks(breaks: Exceptions, changes: ChangeDesc) {
  const mapped = new Map<number, string>();
  for (const [position, separator] of breaks) {
    const next = changes.mapPos(position, 1, MapMode.TrackAfter);
    if (next !== null) mapped.set(next, separator);
  }
  return mapped;
}

const lineBreaks = StateField.define<{ defaultBreak: string; exceptions: Exceptions }>({
  create: () => ({ defaultBreak: "\n", exceptions: new Map() }),
  update(value, transaction) {
    if (!transaction.docChanged && !transaction.effects.some((effect) => effect.is(restoreBreaks))) return value;
    const exceptions = mapBreaks(value.exceptions, transaction.changes);
    for (const effect of transaction.effects) {
      if (effect.is(restoreBreaks)) {
        for (const [position, separator] of effect.value) exceptions.set(position, separator);
      }
    }
    return { defaultBreak: value.defaultBreak, exceptions };
  },
});

export function createComposeState(text: string, extensions: Extension = []) {
  const defaultBreak = text.match(/\r\n?|\n/)?.[0] ?? "\n";
  const exceptions = new Map<number, string>();
  let removed = 0;
  const doc = text.replace(/\r\n?|\n/g, (separator, offset: number) => {
    if (separator !== defaultBreak) exceptions.set(offset - removed, separator);
    removed += separator.length - 1;
    return "\n";
  });
  // CodeMirror uses LF offsets internally, so keep the original separators alongside the text.
  return EditorState.create({
    doc,
    extensions: [
      extensions,
      yaml(),
      indentUnit.of("  "),
      yamlIndent,
      lineBreaks.init(() => ({ defaultBreak, exceptions })),
      invertedEffects.of(({ startState, changes }) => {
        const removed = new Map([...startState.field(lineBreaks).exceptions]
          .filter(([position]) => changes.mapPos(position, 1, MapMode.TrackAfter) === null));
        return removed.size ? [restoreBreaks.of(removed)] : [];
      }),
    ],
  });
}

export function composeText(state: EditorState): string {
  const { defaultBreak, exceptions } = state.field(lineBreaks);
  return state.doc.toString().replace(/\n/g, (_, offset: number) => exceptions.get(offset) ?? defaultBreak);
}
