import { setLang } from "@eondeed/sdk";
import { createMockApi } from "@eondeed/sdk/mock";
import { QueryClient, QueryClientProvider, type QueryKey } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiProvider } from "./api";
import { App } from "./App";
import { to } from "./routes";
import { SimulationSummary } from "./simulation";

// 共享语言组件只在浏览器运行。静态渲染时用相同的语言作为服务端快照。
vi.mock("react", async (importOriginal) => {
  const react = await importOriginal<typeof import("react")>();
  const useSyncExternalStore: typeof react.useSyncExternalStore = (subscribe, read, server = read) =>
    react.useSyncExternalStore(subscribe, read, server);
  return { ...react, useSyncExternalStore };
});

const api = createMockApi({ live: false, seed: 7 });
const txs = await api.txs({ limit: 2 });
const tx = txs.items[0]!;
const assets = await api.assets({ limit: 2 });
const asset = await api.asset(assets.items[0]!.id);
const summary = { source: "ai", name: "模拟铜材", spec: "Cu-CATH-1", quantity: "25.000010", unit: "t" };

function renderPage(path: string, ...data: [QueryKey, unknown][]) {
  vi.stubGlobal("localStorage", { getItem: () => null });
  const client = new QueryClient();
  for (const [key, value] of data) client.setQueryData(key, value);
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <ApiProvider api={api}><App /></ApiProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => setLang("zh"));
afterEach(() => vi.unstubAllGlobals());

describe("浏览器模拟标记", () => {
  it("总览、交易列表和区块详情只标记指定交易，保留原链接和统计口径提示", async () => {
    const items = [{ ...tx, simulation: true }, txs.items[1]];
    const block = await api.block(tx.height);
    const home = renderPage(to.home(), [["summary"], await api.summary()], [["txs", "home"], { items }]);
    expect(home).toContain("全链统计包含模拟交易和模拟仓单");
    const list = renderPage(to.txs(), [["txs", "list", ""], { pages: [{ items }], pageParams: [undefined] }]);
    const detail = renderPage(to.block(tx.height), [["block", String(tx.height)], { ...block, txs: items }]);
    for (const html of [home, list, detail]) {
      expect(html.match(/模拟测试/g)).toHaveLength(1);
      expect(html).toContain(to.tx(tx.txid));
    }
  });

  it("交易和地址详情分别按自身标记展示，收款地址不影响交易", async () => {
    const detail = await api.tx(tx.txid);
    const account = await api.account(tx.sender);
    const incoming = { ...tx, sender: "d".repeat(96), to: tx.sender, type: "PAY", amount: "1000" };
    const renderTx = (simulation?: boolean) =>
      renderPage(to.tx(tx.txid), [["tx-detail", tx.txid], { ...detail, simulation }]);
    const renderAddress = (simulation?: boolean) =>
      renderPage(
        to.address(tx.sender),
        [["account", tx.sender], { ...account, simulation }],
        [["txs", "addr", tx.sender], { pages: [{ items: [incoming] }], pageParams: [undefined] }],
      );
    expect(renderTx(true)).toContain("模拟测试");
    expect(renderTx()).not.toContain("模拟测试");
    const address = renderAddress(true);
    expect(address).toContain("模拟账户");
    expect(address).toContain(to.tx(incoming.txid));
    expect(address).not.toContain("模拟测试");
    expect(renderAddress(false)).not.toContain("模拟账户");
  });

  it("仓单列表保留 ID，详情区分链下摘要和链上记录，只显示公开字段", () => {
    const items = [{ ...assets.items[0], simulation: true }, assets.items[1]];
    const list = renderPage(to.assets(), [["assets", "list", "", ""], { pages: [{ items }], pageParams: [undefined] }]);
    expect(list.match(/模拟测试/g)).toHaveLength(1);
    expect(list).toContain(to.asset(asset.id));
    const detail = {
      ...asset, simulation: true, simulation_summary: { ...summary, extra: "hidden-value" },
      steps: asset.steps.map((step, i) => ({ ...step, simulation: i === 0 })),
    };
    const html = renderPage(to.asset(asset.id), [["asset", asset.id, "head"], detail]);
    for (const text of ["模拟测试", "其中 1 步为模拟交易", "AI 生成", summary.name, summary.spec, "25.000010 吨", "链下测试数据"]) {
      expect(html).toContain(text);
    }
    expect(html).not.toContain("hidden-value");
  });

  it("后端缺少标记、标记类型不对或摘要缺失时不泄露摘要，保留独立的模拟标记", () => {
    for (const simulation of [undefined, false, "true", 1, true]) {
      const detail = { ...asset, simulation, simulation_summary: simulation === true ? undefined : summary };
      const html = renderPage(to.asset(asset.id), [["asset", asset.id, "head"], detail]);
      expect(html.includes("模拟测试")).toBe(simulation === true);
      expect(html).not.toContain(summary.name);
      expect(html).not.toContain("模拟仓单摘要");
    }
  });
});

describe("模拟仓单摘要", () => {
  function render(fields: object) {
    const detail = { ...asset, simulation: true, simulation_summary: { ...summary, ...fields } };
    return renderToStaticMarkup(<SimulationSummary asset={detail} />);
  }

  it.each([
    ["t", "吨", "t"], ["kg", "千克", "kg"], ["piece", "件", "pieces"], ["box", "箱", "boxes"],
    ["bag", "袋", "bags"], ["drum", "桶", "drums"], ["roll", "卷", "rolls"],
    ["pallet", "托盘", "pallets"], ["m3", "立方米", "m³"], ["l", "升", "L"],
  ])("中英文显示单位 %s", (unit, zh, en) => {
    expect(render({ unit })).toContain(`25.000010 ${zh}<`);
    setLang("en");
    expect(render({ unit })).toContain(`25.000010 ${en}<`);
  });

  it("英文区分本地模板和 AI，单位按单复数翻译，精确保留原始数量", () => {
    setLang("en");
    const html = render({ source: "local", quantity: "1.00", unit: "box" });
    expect(html).toContain("Local template");
    expect(html).toContain("1.00 box<");
    expect(html).toContain("fictional goods");
    expect(html).not.toContain("AI-generated");
    expect(render({ unit: "box" })).toContain("25.000010 boxes");
    expect(render({ unit: "m3", quantity: "999999999999999.999999" })).toContain("999999999999999.999999 m³");
  });

  it.each([
    { source: "other" }, { name: "" }, { name: "a".repeat(121) }, { spec: " " },
    { spec: "A\u202eBC" }, { name: "<script>" }, { unit: "__proto__" }, { unit: "ton" },
    { quantity: 1 }, { quantity: "0.00" }, { quantity: "-1" }, { quantity: "1e3" }, { quantity: "1.0000000" },
  ])("忽略无效数据 %j", (fields) => {
    expect(render(fields)).toBe("");
  });
});
