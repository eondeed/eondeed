import { beforeEach, describe, expect, it } from "vitest";
import { nodeErrorText } from "./client";
import { consensusStepLabel, formatAmount, formatBytes, formatDuration, retentionLabel, shortHash, splitHash, timeAgo } from "./format";
import { getLang, setLang } from "./i18n";
import { createMockApi } from "./mock";

it("默认语言是英文", () => {
  expect(getLang()).toBe("en");
});

it("节点会返回的共识阶段都有两种语言的名字", () => {
  // 与 internal/consensus/types.go 的 Step.String 一致。
  for (const step of ["new-height", "propose", "prevote", "precommit", "unknown"]) {
    setLang("zh");
    expect(consensusStepLabel(step)).toMatch(/^\p{Script=Han}+$/u);
    setLang("en");
    expect(consensusStepLabel(step)).toMatch(/^[A-Z][a-z ]+$/);
  }
});

describe("formatAmount", () => {
  it("把最小单位换算成 RWC", () => {
    expect(formatAmount("25000000")).toBe("25");
    expect(formatAmount("1500000")).toBe("1.5");
    expect(formatAmount("12345")).toBe("0.012345");
    expect(formatAmount("0")).toBe("0");
    expect(formatAmount(1_000_000_000_000n)).toBe("1,000,000");
  });
  it("超过 2^53 的金额不丢精度", () => {
    expect(formatAmount("18446744073709551615")).toBe("18,446,744,073,709.551615");
  });
});

describe("其他格式化", () => {
  beforeEach(() => setLang("zh"));
  it("字节数", () => {
    expect(formatBytes(2420)).toBe("2.36 KB");
    expect(formatBytes(812)).toBe("812 B");
    expect(formatBytes(48_200)).toBe("47.1 KB");
  });
  it("哈希截断与分行", () => {
    const h = "ab".repeat(48);
    expect(shortHash(h)).toBe("abababab…ababab");
    expect(splitHash(h)).toEqual(["ab".repeat(24), "ab".repeat(24)]);
  });
  it("时间", () => {
    expect(timeAgo(1000, 1500)).toBe("刚刚");
    expect(timeAgo(0, 42_000)).toBe("42 秒前");
    expect(timeAgo(0, 3 * 3600_000)).toBe("3 小时前");
    expect(formatDuration(2000)).toBe("2.0 秒");
    expect(retentionLabel(3650)).toBe("10 年");
    expect(retentionLabel(90)).toBe("90 天");
  });
});

describe("英文界面", () => {
  beforeEach(() => setLang("en"));
  it("时间和期限跟着语言走", () => {
    expect(timeAgo(0, 42_000)).toBe("42s ago");
    expect(timeAgo(0, 86_400_000)).toBe("1 day ago");
    expect(formatDuration(2000)).toBe("2.0 s");
    expect(retentionLabel(365)).toBe("1 year");
    expect(retentionLabel(3650)).toBe("10 years");
    expect(retentionLabel(1)).toBe("1 day");
  });
  it("后端转来的节点错误", () => {
    const raw = "无法连接节点 http://127.0.0.1:8545: connection refused";
    setLang("zh");
    expect(nodeErrorText(raw)).toBe(raw);
    setLang("en");
    expect(nodeErrorText(raw)).toBe("Can't reach node http://127.0.0.1:8545: connection refused");
    expect(nodeErrorText("3s 内没有响应")).toBe("No response within 3s");
    expect(nodeErrorText("别的错误")).toBe("别的错误");
  });
});

describe("演示数据", () => {
  const api = createMockApi({ seed: 3, blocks: 60, live: false, now: 1_800_000_000_000 });

  it("同一个种子生成同一条链", async () => {
    const again = createMockApi({ seed: 3, blocks: 60, live: false, now: 1_800_000_000_000 });
    expect((await api.blocks()).items[0]?.id).toBe((await again.blocks()).items[0]?.id);
  });

  it("翻页不重不漏", async () => {
    const seen: number[] = [];
    let before: number | undefined;
    for (;;) {
      const page = await api.txs({ limit: 7, before });
      seen.push(...page.items.map((t) => t.seq));
      if (page.next_before === undefined) break;
      before = page.next_before;
    }
    const total = (await api.summary()).totals.txs;
    expect(seen).toEqual(Array.from({ length: total }, (_, i) => total - 1 - i));
  });

  it("仓单的流转路线与当前记录一致", async () => {
    const { items } = await api.assets({ limit: 200 });
    expect(items.length).toBeGreaterThan(0);
    for (const row of items) {
      const a = await api.asset(row.id);
      expect(a.steps[0]?.type).toBe("ISSUE");
      expect(a.version).toBe(a.steps.length - 1);
      expect(a.tier).toBe(a.retention_days >= 3650 ? "dual" : "single");
      // 双签仓单的每一步都带两个签名。
      for (const s of a.steps) expect(s.sig_algs.length).toBe(a.tier === "dual" ? 2 : 1);
    }
  });

  it("单签与双签的字节数之和等于总字节数", async () => {
    const t = (await api.summary()).totals;
    expect(t.single_bytes + t.dual_bytes).toBe(t.tx_bytes);
    expect(t.single_txs + t.dual_txs).toBe(t.txs);
  });
});
