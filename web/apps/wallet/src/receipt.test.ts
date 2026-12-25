import { describe, expect, it } from "vitest";
import { receiptText } from "./i18n/receipt";
import { baseName, buildDoc, newDraft, newIssue, problems, RECEIPT, TEMPLATES, today, touched, type Draft } from "./receipt";

const filled = (more: Record<string, string> = {}): Draft => ({
  extra: [],
  values: {
    "receipt.number": "WR-1",
    "receipt.issue_date": "2026-12-25",
    "receipt.issue_place": "Rotterdam",
    "receipt.contract_date": "2026-12-01",
    "operator.name": "Example Storage Ltd",
    "operator.address": "1 Dock Road",
    "depositor.name": "示例贸易",
    "depositor.address": "示例路 2 号",
    "goods.name": "电解铜",
    "goods.quantity": "25.000",
    "goods.unit": "t",
    "storage.address": "1 Dock Road",
    ...more,
  },
});

describe("仓单表单", () => {
  it("每个项目和选项都有中英文名称，也没有多出来的", () => {
    for (const lang of ["zh", "en"] as const) {
      const text = receiptText[lang];
      const sections = TEMPLATES.flatMap((t) => t.sections);
      const fields = sections.flatMap((s) => s.fields.map((f) => `${s.key}.${f.key}`));
      const options = sections.flatMap((s) => s.fields.flatMap((f) => (f.options ?? []).map((o) => `${f.key}.${o}`)));
      expect(Object.keys(text.sections).sort()).toEqual(sections.map((s) => s.key).sort());
      expect(Object.keys(text.fields).sort()).toEqual(fields.sort());
      expect(Object.keys(text.options).sort()).toEqual([...new Set(options)].sort());
    }
  });

  it("空表单按次序指出每一个必填项", () => {
    const p = problems(RECEIPT, newDraft());
    expect(Object.keys(p)[0]).toBe("receipt.number");
    expect(Object.values(p).every((x) => x === "required")).toBe(true);
    expect(p["insurance.currency"]).toBeUndefined();
    expect(touched(newIssue())).toBe(false);
    expect(touched({ ...newIssue(), receipt: filled() })).toBe(true);
    expect(touched({ ...newIssue(), files: ["/a.pdf"] })).toBe(true);
  });

  it("必填项填全就能签发，没填的不写进资料", () => {
    expect(problems(RECEIPT, filled())).toEqual({});
    expect(buildDoc(RECEIPT, filled({ "goods.name": " 电解铜\t", "goods.spec": "  ", "goods.currency": "USD" }))).toEqual({
      schema: "eondeed/warehouse-receipt/1",
      receipt: { number: "WR-1", issue_date: "2026-12-25", issue_place: "Rotterdam", contract_date: "2026-12-01" },
      operator: { name: "Example Storage Ltd", address: "1 Dock Road" },
      depositor: { name: "示例贸易", address: "示例路 2 号" },
      goods: { name: "电解铜", quantity: "25.000", unit: "t" },
      storage: { address: "1 Dock Road" },
    });
  });

  it("填错的说得出错在哪", () => {
    const of = (more: Record<string, string>) => problems(RECEIPT, filled(more));
    expect(of({ "goods.quantity": "25,000" })).toEqual({ "goods.quantity": "decimal" });
    expect(of({ "goods.quantity": "0.00" })).toEqual({ "goods.quantity": "decimal" });
    expect(of({ "goods.pieces": "1.5" })).toEqual({ "goods.pieces": "integer" });
    expect(of({ "goods.value": "100" })).toEqual({ "goods.currency": "required" });
    expect(of({ "goods.value": "100", "goods.currency": "US" })).toEqual({ "goods.currency": "currency" });
    expect(of({ "storage.start_date": "2026-02-30" })).toEqual({ "storage.start_date": "date" });
    expect(of({ "storage.start_date": "2026-12-20", "storage.end_date": "2026-12-19" })).toEqual({ "storage.end_date": "early" });
    // 按字数算，不按 UTF-16 的长度算，与后台一致。
    expect(of({ "receipt.number": "𠮷".repeat(64) })).toEqual({});
    expect(of({ "receipt.number": "9".repeat(65) })).toEqual({ "receipt.number": "long" });
  });

  it("补充项目：空行不算，半行和重名指出来", () => {
    const d = { ...filled(), extra: [{ label: "", value: "" }, { label: "质押", value: "无" }] };
    expect(problems(RECEIPT, d)).toEqual({});
    expect(buildDoc(RECEIPT, d).extra).toEqual([{ label: "质押", value: "无" }]);
    expect(problems(RECEIPT, { ...d, extra: [{ label: "a", value: "" }, { label: "", value: "b" }] })).toEqual({ "extra.0.value": "required", "extra.1.label": "required" });
    expect(problems(RECEIPT, { ...d, extra: [{ label: "a", value: "1" }, { label: " a", value: "2" }] })).toEqual({ "extra.1.label": "duplicate" });
  });

  it("小工具", () => {
    expect(today(new Date(2026, 0, 5))).toBe("2026-01-05");
    expect(baseName("/a/b/质检报告.pdf")).toBe("质检报告.pdf");
    expect(baseName("C:\\docs\\a.pdf")).toBe("a.pdf");
  });
});
