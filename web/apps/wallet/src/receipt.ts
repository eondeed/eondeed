// 仓单内容：表单里填的东西怎么检查、怎么变成要签发的资料。
// 有哪些项目、哪些必填，由 templates.json 决定。它和后台用的是同一份（internal/doctemplate），
// 后台签发之前会再检查一遍。
import templates from "./templates.json";

export type FieldType = "text" | "decimal" | "integer" | "date" | "choice" | "currency";

export interface Field {
  key: string;
  type: FieldType;
  required?: boolean;
  max?: number;
  options?: string[];
  /** 同一节里的另一个项目，那一项没填时这一项不能填。 */
  only_with?: string;
  /** 同一节里的另一个日期，这个日期不能比它早。 */
  not_before?: string;
}

export interface Section {
  key: string;
  fields: Field[];
}

export interface Template {
  id: string;
  sections: Section[];
}

export const TEMPLATES = templates as Template[];
export const RECEIPT = TEMPLATES[0]!;

export const MAX_EXTRA = 50;
export const MAX_LABEL = 40;
export const MAX_VALUE = 500;
export const MAX_FILES = 20;

export interface ExtraRow {
  label: string;
  value: string;
}

export interface Draft {
  /** 键是“节.项目”。 */
  values: Record<string, string>;
  extra: ExtraRow[];
}

export type Problem = "required" | "decimal" | "integer" | "date" | "early" | "currency" | "long" | "duplicate";

export const fieldId = (section: string, field: string) => `${section}.${field}`;

/** 存进资料之前的整理：控制字符换成空格，去掉首尾空白。 */
export function clean(v: string): string {
  return v.replace(/\p{Cc}+/gu, " ").trim();
}

/** 今天的日期，按本机时区。 */
export function today(now = new Date()): string {
  const two = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}`;
}

export function newDraft(): Draft {
  return { values: { "receipt.issue_date": today() }, extra: [] };
}

/** 签发页上填的全部内容。 */
export interface IssueDraft {
  holder: string;
  days: string;
  receipt: Draft;
  /** 附件在本机的位置。 */
  files: string[];
}

export function newIssue(): IssueDraft {
  return { holder: "", days: "365", receipt: newDraft(), files: [] };
}

/** 每个账户没签完的草稿。只在内存里，不写磁盘，退出钱包就没了。 */
export const drafts = new Map<string, IssueDraft>();

/** 是不是填过东西。期限和签发日期是自动填上的，不算。 */
export function touched(d: IssueDraft): boolean {
  const blank = newIssue();
  return (
    d.holder !== "" ||
    d.days !== blank.days ||
    d.files.length > 0 ||
    d.receipt.extra.length > 0 ||
    Object.entries(d.receipt.values).some(([k, v]) => v !== (blank.receipt.values[k] ?? ""))
  );
}

function validDate(v: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(v)) return false;
  const d = new Date(`${v}T00:00:00Z`);
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === v;
}

function checkValue(f: Field, v: string): Problem | null {
  switch (f.type) {
    case "text":
      return [...v].length > (f.max ?? 0) ? "long" : null;
    case "decimal":
      return /^(0|[1-9]\d{0,14})(\.\d{1,6})?$/.test(v) && /[1-9]/.test(v) ? null : "decimal";
    case "integer":
      return /^[1-9]\d{0,14}$/.test(v) ? null : "integer";
    case "date":
      return validDate(v) ? null : "date";
    case "currency":
      return /^[A-Z]{3}$/.test(v) ? null : "currency";
    case "choice":
      return null;
  }
}

/** 填得不对的地方，键是“节.项目”，补充项目是“extra.序号.label”和“extra.序号.value”。 */
export function problems(t: Template, d: Draft): Record<string, Problem> {
  const out: Record<string, Problem> = {};
  for (const s of t.sections) {
    const get = (key: string) => clean(d.values[fieldId(s.key, key)] ?? "");
    for (const f of s.fields) {
      const id = fieldId(s.key, f.key);
      if (f.only_with && !get(f.only_with)) continue;
      const v = get(f.key);
      const p = v ? checkValue(f, v) : f.required ? "required" : null;
      if (p) out[id] = p;
      else if (v && f.not_before && v < get(f.not_before)) out[id] = "early";
    }
  }
  const labels = d.extra.map((x) => clean(x.label));
  d.extra.forEach((x, i) => {
    const label = labels[i]!;
    const value = clean(x.value);
    if (!label && !value) return;
    if (!label) out[`extra.${i}.label`] = "required";
    else if ([...label].length > MAX_LABEL) out[`extra.${i}.label`] = "long";
    else if (labels.indexOf(label) !== i) out[`extra.${i}.label`] = "duplicate";
    if (!value) out[`extra.${i}.value`] = "required";
    else if ([...value].length > MAX_VALUE) out[`extra.${i}.value`] = "long";
  });
  return out;
}

/** 组出要签发的资料。没填的项目不写进去。 */
export function buildDoc(t: Template, d: Draft): Record<string, unknown> {
  const doc: Record<string, unknown> = { schema: t.id };
  for (const s of t.sections) {
    const get = (key: string) => clean(d.values[fieldId(s.key, key)] ?? "");
    const values: Record<string, string> = {};
    for (const f of s.fields) {
      if (f.only_with && !get(f.only_with)) continue;
      const v = get(f.key);
      if (v) values[f.key] = v;
    }
    if (Object.keys(values).length) doc[s.key] = values;
  }
  const extra = d.extra.map((x) => ({ label: clean(x.label), value: clean(x.value) })).filter((x) => x.label || x.value);
  if (extra.length) doc.extra = extra;
  return doc;
}

/** 路径里最后的文件名。 */
export function baseName(path: string): string {
  return path.slice(Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1);
}
