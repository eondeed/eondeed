// 假后台要和真后台（internal/walletapp）守同一份约定，界面才能放心地拿它来演示。
// 这里把界面依赖的几条约定钉住。
import { describe, expect, it } from "vitest";
import { createMockTransport, MOCK_PASSWORD } from "./mock";
import type { Confirmation, Events, ProgressEvent } from "./types";
import { WalletError } from "./types";

function collect(t: ReturnType<typeof createMockTransport>) {
  const seen: { event: keyof Events; data: unknown }[] = [];
  t.subscribe((event, data) => void seen.push({ event, data }));
  return seen;
}

async function waitFor<T>(find: () => T | undefined, ms = 5000): Promise<T> {
  const until = Date.now() + ms;
  for (;;) {
    const v = find();
    if (v !== undefined) return v;
    if (Date.now() > until) throw new Error("等不到预期的通知");
    await new Promise((r) => setTimeout(r, 25));
  }
}

describe("假后台", () => {
  it("口令不对时不解锁，报 bad_password", async () => {
    const t = createMockTransport();
    const [first] = await t.call("keys.list");
    await expect(t.call("session.unlock", { name: first!.name, password: "not-the-password" })).rejects.toMatchObject({
      code: "bad_password",
    });
    expect((await t.call("keys.list"))[0]!.unlocked).toBe(false);
    await t.call("session.unlock", { name: first!.name, password: MOCK_PASSWORD });
    expect((await t.call("keys.list"))[0]!.unlocked).toBe(true);
  });

  it("存证期限到了阈值，签发就要双签", async () => {
    const t = createMockTransport();
    const [issuer, holder] = await t.call("keys.list");
    const { params } = await t.call("chain.status");
    const base = { kind: "issue" as const, from: issuer!.name, to: holder!.address, doc: { 品名: "铜" } };

    const short = await t.call("tx.preview", { ...base, days: params.dual_sig_min_days - 1 });
    expect(short.tier).toBe("single");
    expect(short.sigs.map((s) => s.alg)).toEqual(["ML-DSA-44"]);

    const long = await t.call("tx.preview", { ...base, days: params.dual_sig_min_days });
    expect(long.tier).toBe("dual");
    expect(long.sigs.map((s) => s.alg)).toEqual(["ML-DSA-44", "SLH-DSA-SHA2-128s"]);
    // 多出来的正好是一份 SLH-DSA 签名，手续费按字节涨。
    expect(long.size - short.size).toBe(7856);
    expect(BigInt(long.fee) - BigInt(short.fee)).toBe(7856n);
    // 预览不需要解锁。
    expect(issuer!.unlocked).toBe(false);
  });

  it("签发带附件：预览给出要承诺的整份资料，附件变了就不签，核验时看到同一份", async () => {
    const t = createMockTransport();
    const seen = collect(t);
    const [issuer, holder] = await t.call("keys.list");
    await t.call("session.unlock", { name: issuer!.name, password: MOCK_PASSWORD });
    const req = { kind: "issue" as const, from: issuer!.name, to: holder!.address, days: 365, doc: { 品名: "铜" }, files: ["/a/报告.pdf"] };
    const pre = await t.call("tx.preview", req);
    expect(pre.files).toMatchObject([{ name: "报告.pdf" }]);
    expect(pre.document).toEqual({ 品名: "铜", attachments: pre.files });
    await expect(t.call("tx.send", { ...req, files: ["/a/别的.pdf"], doc_hash: pre.doc_hash })).rejects.toMatchObject({ code: "invalid" });
    const sent = await t.call("tx.send", { ...req, doc_hash: pre.doc_hash });
    await waitFor(() => seen.find((e) => e.event === "tx.confirmed"));
    const res = await t.call("doc.verify", { asset_id: sent.asset_id, as: issuer!.name, files_dir: "/out" });
    expect(res.document).toEqual(pre.document);
    expect(res.saved_files).toEqual(["/out/报告.pdf"]);
  });

  it("没解锁不能签名", async () => {
    const t = createMockTransport();
    const [a, b] = await t.call("keys.list");
    await expect(t.call("tx.send", { kind: "pay", from: a!.name, to: b!.address, amount: "1rwc" })).rejects.toMatchObject({ code: "locked" });
  });

  it("发送：进度通知带着请求编号，确认后余额变了，活动里有记录", async () => {
    const t = createMockTransport();
    const seen = collect(t);
    const [a, b] = await t.call("keys.list");
    await t.call("session.unlock", { name: a!.name, password: MOCK_PASSWORD });
    const before = BigInt((await t.call("account.get", { account: b!.address })).balance);

    let requestId = 0;
    const sent = await t.call("tx.send", { kind: "pay", from: a!.name, to: b!.address, amount: "2.5rwc" }, { onRequestId: (id) => (requestId = id) });
    expect(sent.status).toBe("pending");
    const stages = seen.filter((e) => e.event === "tx.progress").map((e) => e.data as ProgressEvent);
    expect(stages.map((s) => s.stage)).toEqual(["signing", "signed", "submitting"]);
    expect(stages.every((s) => s.request_id === requestId)).toBe(true);

    const done = await waitFor(() => seen.find((e) => e.event === "tx.confirmed")?.data as Confirmation | undefined);
    expect(done.txid).toBe(sent.txid);
    expect(BigInt((await t.call("account.get", { account: b!.address })).balance) - before).toBe(2_500_000n);
    const [latest] = await t.call("activity.list", { account: a!.name });
    expect(latest).toMatchObject({ txid: sent.txid, status: "confirmed", kind: "pay" });
  });

  it("双签仓单省略 SLH-DSA：节点拒绝，仓单不变，活动里记下被拒绝", async () => {
    const t = createMockTransport();
    const accounts = await t.call("keys.list");
    const holder = accounts[1]!;
    await t.call("session.unlock", { name: holder.name, password: MOCK_PASSWORD });
    const { held } = await t.call("asset.list", { account: holder.address });
    const dual = held.find((a) => a.tier === "dual" && a.status === "active")!;
    const req = { kind: "transfer" as const, from: holder.name, to: accounts[0]!.address, asset_id: dual.id, omit_slhdsa: true };

    expect((await t.call("tx.preview", req)).omits_required_sig).toBe(true);
    const err = await t.call("tx.send", req).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(WalletError);
    expect((err as WalletError).code).toBe("rejected");

    const after = await t.call("asset.get", { id: dual.id });
    expect(after.holder).toBe(holder.address);
    expect(after.version).toBe(dual.version);
    const [latest] = await t.call("activity.list", { account: holder.name });
    expect(latest).toMatchObject({ kind: "transfer", status: "rejected" });
  });

  it("断线时节点其实收到了：下一次的摘要里带着上一笔，再发之后不再提醒", async () => {
    const t = createMockTransport({ drop: "received" });
    const seen = collect(t);
    const [a, b] = await t.call("keys.list");
    await t.call("session.unlock", { name: a!.name, password: MOCK_PASSWORD });
    const pay = { kind: "pay" as const, from: a!.name, to: b!.address, amount: "1rwc" };
    expect((await t.call("tx.preview", pay)).unresolved).toBeUndefined();
    await expect(t.call("tx.send", pay)).rejects.toMatchObject({ code: "uncertain" });
    expect((await t.call("tx.preview", pay)).unresolved).toMatchObject([{ kind: "pay", status: "pending" }]);
    await waitFor(() => seen.find((e) => e.event === "tx.confirmed"));
    expect((await t.call("tx.preview", pay)).unresolved).toMatchObject([{ status: "confirmed" }]);
    await t.call("tx.send", pay);
    expect((await t.call("tx.preview", pay)).unresolved).toBeUndefined();
  });

  it("断线时节点没有收到：一直提醒，直到序号被下一笔用掉", async () => {
    const t = createMockTransport({ drop: "lost" });
    const seen = collect(t);
    const [a, b] = await t.call("keys.list");
    await t.call("session.unlock", { name: a!.name, password: MOCK_PASSWORD });
    const pay = { kind: "pay" as const, from: a!.name, to: b!.address, amount: "1rwc" };
    await expect(t.call("tx.send", pay)).rejects.toMatchObject({ code: "uncertain" });
    await t.call("tx.send", pay);
    expect((await t.call("tx.preview", pay)).unresolved).toMatchObject([{ status: "unknown" }]);
    await waitFor(() => seen.find((e) => e.event === "tx.confirmed"));
    expect((await t.call("tx.preview", pay)).unresolved).toBeUndefined();
    expect((await t.call("activity.list", { account: a!.name }))[1]).toMatchObject({ status: "rejected" });
  });

  it("返回的是副本，界面改了它不会改到后台", async () => {
    const t = createMockTransport();
    const list = await t.call("book.list");
    list[0]!.label = "被界面改掉的名字";
    expect((await t.call("book.list"))[0]!.label).not.toBe("被界面改掉的名字");
  });
});

describe("假后台的演示数据", () => {
  it("每一步历史的高度都在链上已有的范围里", async () => {
    const t = createMockTransport();
    const { height } = (await t.call("chain.status")).status;
    const [first] = await t.call("keys.list");
    const { held, issued } = await t.call("asset.list", { account: first!.address });
    const all = [...held, ...issued];
    expect(all.length).toBeGreaterThan(0);
    for (const a of all) {
      for (const step of await t.call("asset.history", { id: a.id })) {
        expect(step.height).toBeGreaterThan(0);
        expect(step.height).toBeLessThanOrEqual(height);
      }
    }
    for (const act of await t.call("activity.list", { account: first!.name })) {
      if (act.height !== undefined) expect(act.height).toBeGreaterThan(0);
    }
  });
});
