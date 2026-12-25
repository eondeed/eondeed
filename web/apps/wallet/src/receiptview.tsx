// 把一份仓单资料完整地显示出来。签名前的摘要和核验资料包都用它，
// 签的内容和验的内容看起来是同一个样子。
import { formatBytes, messages } from "@eondeed/sdk";
import { HashText, useMessages } from "@eondeed/ui";
import { Paperclip } from "lucide-react";
import type { ReactNode } from "react";
import { useM } from "./i18n";
import { receiptText } from "./i18n/receipt";
import { Field, Fields } from "./kit";
import { TEMPLATES, type Section } from "./receipt";
import type { FileInfo } from "./types";

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj => typeof v === "object" && v !== null && !Array.isArray(v);
const show = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));

/** 资料的一节：小标题在左，内容在右。 */
function Block({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <section className="part">
      <h3 className="heading t-3">{title}</h3>
      <div className="min-w-0">{children}</div>
    </section>
  );
}

function Rows({ rows }: { rows: { key: string; label: string; value: ReactNode }[] }) {
  return (
    <Fields className="selectable break-words">
      {rows.map((r) => (
        <Field key={r.key} label={r.label}>
          {r.value}
        </Field>
      ))}
    </Fields>
  );
}

function sectionRows(s: Section, values: Obj, text: ReturnType<typeof messages<(typeof receiptText)["zh"]>>) {
  const option = (key: string, v: unknown) => text.options[`${key}.${show(v)}`] ?? show(v);
  return s.fields
    .filter((f) => values[f.key] !== undefined && f.type !== "currency")
    .map((f) => {
      const v = values[f.key];
      // 币种跟在它说明的那个金额后面。
      const currency = s.fields.find((x) => x.type === "currency" && x.only_with === f.key);
      return {
        key: f.key,
        label: text.fields[`${s.key}.${f.key}`] ?? f.key,
        value: f.type === "choice" ? option(f.key, v) : currency ? `${show(v)} ${show(values[currency.key] ?? "")}` : show(v),
      };
    });
}

export function ReceiptView({ doc, files = [] }: { doc: unknown; files?: FileInfo[] }) {
  const m = useM();
  const text = useMessages(receiptText);
  if (!isObj(doc)) {
    return <pre className="selectable max-h-64 overflow-auto rounded-control bg-(--tile) p-4 font-mono text-[0.86em]">{JSON.stringify(doc, null, 2)}</pre>;
  }
  const template = TEMPLATES.find((t) => t.id === doc.schema);
  const extra = Array.isArray(doc.extra) ? doc.extra.filter(isObj) : [];
  return (
    <div>
      {template ? (
        <>
          {template.sections.map((s) => {
            const values = doc[s.key];
            return (
              isObj(values) && (
                <Block key={s.key} title={text.sections[s.key]}>
                  <Rows rows={sectionRows(s, values, text)} />
                </Block>
              )
            );
          })}
          {extra.length > 0 && (
            <Block title={text.extra}>
              <Rows rows={extra.map((x, i) => ({ key: String(i), label: show(x.label), value: show(x.value) }))} />
            </Block>
          )}
        </>
      ) : (
        // 没有模板的资料，写了什么就列什么。附件在下面另列。
        <Rows rows={Object.entries(doc).filter(([k]) => !(k === "attachments" && files.length > 0)).map(([k, v]) => ({ key: k, label: k, value: show(v) }))} />
      )}
      {files.length > 0 && (
        <Block title={m.files.title(files.length)}>
          <ul className="grid gap-4">
            {files.map((f) => (
              <li key={f.name} className="grid grid-cols-[auto_1fr_auto] items-baseline gap-x-3">
                <Paperclip aria-hidden size={17} className="self-center text-fg-2" />
                <span className="selectable min-w-0 break-all">{f.name}</span>
                <span className="num text-fg-2">{formatBytes(f.size)}</span>
                <span className="col-start-2 flex min-w-0 flex-wrap items-baseline gap-x-2 text-fg-2">
                  SHA3-384
                  <HashText value={f.sha3_384} head={16} tail={12} />
                </span>
              </li>
            ))}
          </ul>
        </Block>
      )}
    </div>
  );
}
