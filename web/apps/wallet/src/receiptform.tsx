// 仓单内容的表单，按 templates.json 生成。
import { useMessages, cx } from "@eondeed/ui";
import { FileText, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useM } from "./i18n";
import { receiptText } from "./i18n/receipt";
import { FieldError, FormField } from "./kit";
import { baseName, fieldId, MAX_EXTRA, MAX_FILES, MAX_LABEL, MAX_VALUE, type Draft, type Field, type Problem, type Section, type Template } from "./receipt";
import { useWallet } from "./store";

/** 把焦点放到第一个填错的项目上。等画面更新完再动，说明文字会把后面的内容往下推。 */
export function focusField(id: string): void {
  setTimeout(() => {
    const el = document.querySelector<HTMLElement>(`[data-field="${CSS.escape(id)}"]`);
    const main = el?.closest("main");
    if (!el || !main) return;
    // 只移动表单的滚动区，避免矮窗口的标题栏一起滚动。
    main.scrollTop += el.getBoundingClientRect().top - main.getBoundingClientRect().top - (main.clientHeight - el.offsetHeight) / 2;
    el.focus({ preventScroll: true });
  });
}

export function ReceiptForm({
  template,
  draft,
  onChange,
  problems,
  strict,
}: {
  template: Template;
  draft: Draft;
  onChange: (d: Draft) => void;
  problems: Record<string, Problem>;
  /** 点过“继续”之后，没填的必填项也标出来。在那之前只指出填错的。 */
  strict: boolean;
}) {
  const m = useM();
  const text = useMessages(receiptText);
  const [left, setLeft] = useState<Record<string, boolean>>({});

  const set = (id: string, v: string) => onChange({ ...draft, values: { ...draft.values, [id]: v } });
  const errorOf = (id: string, max = 0): string | undefined => {
    const p = problems[id];
    if (!p || !(strict || (left[id] && p !== "required"))) return undefined;
    return p === "long" ? m.receipt.problem.long(max) : m.receipt.problem[p];
  };
  const attrs = (id: string, max = 0) => ({
    "data-field": id,
    "aria-invalid": !!errorOf(id, max),
    onBlur: () => setLeft((x) => (x[id] ? x : { ...x, [id]: true })),
  });

  const control = (s: Section, f: Field) => {
    const id = fieldId(s.key, f.key);
    const value = draft.values[id] ?? "";
    const common = { ...attrs(id, f.max), value, "aria-required": f.required };
    if (f.type === "choice") {
      return (
        <select {...common} onChange={(e) => set(id, e.target.value)} className={cx("input select", !value && "text-fg-3")}>
          <option value="">{m.receipt.choose}</option>
          {f.options?.map((o) => (
            <option key={o} value={o}>
              {text.options[`${f.key}.${o}`]}
            </option>
          ))}
        </select>
      );
    }
    if (f.type === "date") return <input {...common} type="date" max="9999-12-31" data-empty={!value || undefined} onChange={(e) => set(id, e.target.value)} className="input num" />;
    if ((f.max ?? 0) > 240) return <textarea {...common} data-single-line rows={2} onChange={(e) => set(id, e.target.value.replace(/\n/g, " "))} className="input resize-none" />;
    const numeric = f.type === "decimal" || f.type === "integer";
    return (
      <input {...common} inputMode={f.type === "decimal" ? "decimal" : f.type === "integer" ? "numeric" : undefined} onChange={(e) => set(id, e.target.value)} className={cx("input", numeric && "num")} />
    );
  };

  const field = (s: Section, f: Field) => {
    const id = fieldId(s.key, f.key);
    // 金额和它的币种放在一格里。
    const currency = s.fields.find((x) => x.type === "currency" && x.only_with === f.key);
    const cid = currency && fieldId(s.key, currency.key);
    const wide = (f.max ?? 0) >= 240;
    return (
      <div key={id} className={cx("min-w-0", wide && "col-span-2")}>
        <FormField label={text.fields[id]} required={f.required} error={errorOf(id, f.max) ?? (cid && errorOf(cid) ? m.receipt.problem.currency : undefined)}>
          {cid ? (
            <span className="grid grid-cols-[1fr_5.5rem] gap-2">
              {control(s, f)}
              <input
                {...attrs(cid)}
                value={draft.values[cid] ?? ""}
                onChange={(e) => set(cid, e.target.value.toUpperCase())}
                maxLength={3}
                spellCheck={false}
                aria-label={text.fields[cid]}
                placeholder="USD"
                className="input"
              />
            </span>
          ) : (
            control(s, f)
          )}
        </FormField>
      </div>
    );
  };

  const setRow = (i: number, patch: Partial<Draft["extra"][number]>) => onChange({ ...draft, extra: draft.extra.map((x, j) => (j === i ? { ...x, ...patch } : x)) });

  return (
    <>
      {template.sections.map((s) => (
        <FormSection key={s.key} title={text.sections[s.key]!} optional={!s.fields.some((f) => f.required && !f.only_with)}>
          <div className="grid grid-cols-2 gap-5">{s.fields.filter((f) => f.type !== "currency").map((f) => field(s, f))}</div>
        </FormSection>
      ))}
      <FormSection title={text.extra} optional>
        {draft.extra.length > 0 && (
          <ul className="mb-4 grid gap-3">
            {draft.extra.map((x, i) => {
              const at = `extra.${i}`;
              const error = errorOf(`${at}.label`, MAX_LABEL) ?? errorOf(`${at}.value`, MAX_VALUE);
              return (
                <li key={i}>
                  <div className="grid grid-cols-[11rem_1fr_auto] gap-2">
                    <input {...attrs(`${at}.label`, MAX_LABEL)} value={x.label} onChange={(e) => setRow(i, { label: e.target.value })} placeholder={m.receipt.extraLabel} aria-label={m.receipt.extraLabelOf(i + 1)} className="input" />
                    <input {...attrs(`${at}.value`, MAX_VALUE)} value={x.value} onChange={(e) => setRow(i, { value: e.target.value })} placeholder={m.receipt.extraValue} aria-label={m.receipt.extraValueOf(i + 1)} className="input" />
                    <RemoveButton label={m.receipt.removeExtra(i + 1)} onClick={() => onChange({ ...draft, extra: draft.extra.filter((_, j) => j !== i) })} />
                  </div>
                  {error && <FieldError>{error}</FieldError>}
                </li>
              );
            })}
          </ul>
        )}
        {draft.extra.length < MAX_EXTRA && (
          <button type="button" className="btn btn-sm" onClick={() => onChange({ ...draft, extra: [...draft.extra, { label: "", value: "" }] })}>
            <Plus size={17} />
            {m.receipt.addExtra}
          </button>
        )}
      </FormSection>
    </>
  );
}

/** 表单的一节：标题在左，要填的在右。 */
export function FormSection({ title, optional = false, children }: { title: string; optional?: boolean; children: ReactNode }) {
  const m = useM();
  return (
    <section aria-label={title} className="part">
      <h2 className="heading t-3">
        {title}
        {optional && <span className="mt-1 block text-base font-normal tracking-normal text-fg-2">{m.receipt.optional}</span>}
      </h2>
      <div className="min-w-0">{children}</div>
    </section>
  );
}

function RemoveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} aria-label={label} className="grid size-11 shrink-0 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg">
      <Trash2 size={17} />
    </button>
  );
}

/** 选附件。这里只有路径：文件由后台读，大小和 SHA3-384 在摘要页上看。 */
export function FilePicker({ paths, onChange }: { paths: string[]; onChange: (paths: string[]) => void }) {
  const m = useM();
  const { t } = useWallet();
  async function add() {
    const picked = await t.pickOpenPaths(m.files.pickTitle);
    onChange([...new Set([...paths, ...picked])].slice(0, MAX_FILES));
  }
  return (
    <div className="grid gap-5">
      <p className="text-fg-2">{m.files.note}</p>
      {paths.length > 0 && (
        <ul className="divide-y divide-line border-y border-line-strong">
          {paths.map((p) => (
            <li key={p} className="flex items-center gap-3.5 py-2">
              <FileText aria-hidden size={19} className="shrink-0 text-fg-2" />
              <span className="min-w-0 flex-1" title={p}>
                <span className="block truncate">{baseName(p)}</span>
                <span className="block truncate font-mono text-[0.86em] text-fg-2">{p}</span>
              </span>
              <RemoveButton label={m.files.remove(baseName(p))} onClick={() => onChange(paths.filter((x) => x !== p))} />
            </li>
          ))}
        </ul>
      )}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <button type="button" className="btn" disabled={paths.length >= MAX_FILES} onClick={() => void add()}>
          <Plus size={18} />
          {m.files.add}
        </button>
        <span className="text-fg-2">{m.files.limits}</span>
      </div>
    </div>
  );
}
