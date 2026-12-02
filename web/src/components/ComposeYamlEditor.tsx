import { autocompletion } from "@codemirror/autocomplete";
import { indentWithTab } from "@codemirror/commands";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { lintGutter, linter } from "@codemirror/lint";
import { EditorView, keymap, placeholder as editorPlaceholder } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { basicSetup } from "codemirror";
import { useEffect, useId, useRef, useState } from "react";
import { composeText, createComposeState } from "../compose/editorState";
import { completeCompose } from "../compose/schema";
import { type ComposeDiagnostic, validateCompose } from "../compose/validate";
import "./ComposeYamlEditor.css";

const highlights = syntaxHighlighting(HighlightStyle.define([
  { tag: tags.definition(tags.propertyName), color: "var(--md-sys-color-primary)", fontWeight: "600" },
  { tag: tags.string, color: "var(--md-sys-color-tertiary)" },
  { tag: [tags.keyword, tags.labelName, tags.typeName], color: "var(--md-sys-color-secondary)" },
  { tag: tags.comment, color: "var(--md-sys-color-on-surface-variant)", fontStyle: "italic" },
]));

type Props = {
  initial: string;
  onChange: (text: string) => void;
  placeholder?: string;
};

export default function ComposeYamlEditor({ initial, onChange, placeholder }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const text = useRef(initial);
  const issueCountId = useId();
  const [diagnostics, setDiagnostics] = useState<ComposeDiagnostic[] | null>(null);

  useEffect(() => {
    if (!host.current) return;
    const view = new EditorView({
      parent: host.current,
      state: createComposeState(text.current, [
        basicSetup,
        highlights,
        keymap.of([indentWithTab]),
        EditorView.contentAttributes.of({
          "aria-label": "Compose file",
          "aria-describedby": issueCountId,
          spellcheck: "false",
        }),
        placeholder ? editorPlaceholder(placeholder) : [],
        autocompletion({ override: [(context) => {
          const line = context.state.doc.lineAt(context.pos);
          const prefix = line.text.slice(0, context.pos - line.from);
          if (!context.explicit && !/[\w.+-]$|:\s*$/.test(prefix)) return null;
          return completeCompose(context.state.doc.toString(), context.pos);
        }] }),
        lintGutter(),
        linter((view) => {
          const issues = validateCompose(view.state.doc.toString());
          setDiagnostics(issues);
          return issues.map(({ from, to, line, column, message, source }) => ({
            from, to,
            message: `${line}:${column} ${message}`,
            severity: source === "yaml" ? "error" : "warning",
          }));
        }, { delay: 300 }),
        EditorView.updateListener.of((update) => {
          if (!update.docChanged) return;
          text.current = composeText(update.state);
          onChange(text.current);
        }),
      ]),
    });
    return () => view.destroy();
  }, [issueCountId, onChange, placeholder]);

  const count = diagnostics?.length;
  return (
    <div className="compose-yaml">
      <span className="compose-yaml-label">Compose file</span>
      <div ref={host} />
      <p id={issueCountId} className="muted compose-yaml-count" role="status">
        {count !== undefined && `${count} ${count === 1 ? "issue" : "issues"}`}
      </p>
      {!!count && (
        <ul className="compose-yaml-issues">
          {diagnostics?.map(({ line, column, message, source }) => (
            <li key={JSON.stringify([line, column, message])}>
              <code>{line}:{column}</code> <span>{source === "yaml" ? "YAML" : "Compose"} · {message}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
