import { history, insertNewlineAndIndent, redo, undo } from "@codemirror/commands";
import { describe, expect, it } from "vitest";
import { createComposeState, composeText } from "./editorState";

describe("Compose editor text", () => {
  it.each(["\n", "\r\n", "\r"])("preserves formatting with %j line endings", (separator) => {
    const text = ["# stack", "services:   ", "  web: { image: nginx } # keep", "", ""].join(separator);
    expect(composeText(createComposeState(text))).toBe(text);
  });

  it("preserves mixed line endings when editing another part of the document", () => {
    const text = "# stack\r\nservices:   \n  web: { image: nginx }\r# keep\n";
    const state = createComposeState(text);
    expect(composeText(state)).toBe(text);
    const from = state.doc.toString().indexOf("nginx");
    expect(composeText(state.update({ changes: { from, to: from + 5, insert: "redis" } }).state))
      .toBe(text.replace("nginx", "redis"));
  });

  it("restores mixed line endings through undo and redo", () => {
    const text = "# stack\r\nservices:   \n  web: { image: nginx }\r# keep\n";
    let state = createComposeState(text, history());
    const from = state.doc.line(2).to;
    const dispatch: Parameters<typeof undo>[0]["dispatch"] = (transaction) => { state = transaction.state; };
    dispatch(state.update({ changes: { from, to: from + 1 } }));
    expect(composeText(state)).toBe(text.replace("   \n", "   "));
    expect(undo({ state, dispatch })).toBe(true);
    expect(composeText(state)).toBe(text);
    expect(redo({ state, dispatch })).toBe(true);
    expect(composeText(state)).toBe(text.replace("   \n", "   "));
  });

  it.each([
    ["services:", 2],
    ["services:\n  web: # application", 4],
    ["services:\n  web:\n    image: nginx", 4],
    ["services:\n  web:\n    labels:\n      - nested:", 10],
    ["services:\n  web:\n    command: |\n      echo 'key:'", 6],
  ])("indents a new line after %j", (text, indentation) => {
    const initial = createComposeState(text);
    const state = initial.update({ selection: { anchor: initial.doc.length } }).state;
    expect(insertNewlineAndIndent({
      state,
      dispatch: ({ state: next }) => expect(composeText(next)).toBe(text + "\n" + " ".repeat(indentation)),
    })).toBe(true);
  });
});
