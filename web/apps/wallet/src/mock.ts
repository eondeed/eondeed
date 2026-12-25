// 演示用的假后台：在浏览器里模拟 `rwa serve --stdio`，让界面不靠 Tauri 和节点也能走通。
// 数据是编的，签名只是等一会儿。界面上会一直标着“演示数据”。
import type { Lang, NodeStatus, Params, Tier } from "@eondeed/sdk";
import type { EventHandler, SendOptions, Transport } from "./transport";
import {
  WalletError,
  type AccountView,
  type Activity,
  type Contact,
  type Events,
  type FileInfo,
  type HistoryStep,
  type KeyEntry,
  type Method,
  type Methods,
  type Preview,
  type Settings,
  type TxRequest,
  type WalletAsset,
} from "./types";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";
const SIG_BYTES: Record<string, number> = { [ML]: 2420, [SLH]: 7856 };
const PARAMS: Params = {
  base_fee: 1000,
  register_fee: 10_000,
  block_reward: 1_000_000,
  max_block_bytes: 2 << 20,
  max_tx_bytes: 16 << 10,
  block_interval_ms: 2000,
  dual_sig_min_days: 3650,
};
const BODY_BYTES = { register: 2660, pay: 172, issue: 228, transfer: 232, redeem: 180 } as const;
/** 演示账户的口令，写在锁屏的提示里。 */
export const MOCK_PASSWORD = "demo1234";

function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** 由文字算出一个固定的 96 位十六进制数，冒充哈希。 */
function hashOf(text: string): string {
  let seed = 2166136261;
  for (const c of text) seed = Math.imul(seed ^ c.codePointAt(0)!, 16777619);
  const next = rng(seed);
  return Array.from({ length: 96 }, () => Math.floor(next() * 16).toString(16)).join("");
}

/** 假装读了一个附件。 */
function fakeFile(path: string): FileInfo {
  const name = path.slice(path.lastIndexOf("/") + 1);
  return { name, size: 20_000 + (parseInt(hashOf(path).slice(0, 6), 16) % 900_000), sha3_384: hashOf(path) };
}

interface Acct {
  name: string;
  address: string;
  password: string;
  unlocked: boolean;
}

interface Chain {
  balance: bigint;
  nonce: number;
  registered: boolean;
}

/**
 * fresh 为真时本机一个账户也没有，用来演示第一次打开钱包的引导。
 * lang 决定演示数据（联系人、仓单资料）用哪种语言写，打开之后不再变。
 * drop 让第一次提交断线：received 表示节点其实收到了，lost 表示没有收到。
 */
export function createMockTransport(opts: { fresh?: boolean; lang?: Lang; drop?: string | null } = {}): Transport {
  let drop = opts.drop === "received" || opts.drop === "lost" ? opts.drop : null;
  const say = <T,>(zh: T, en: T): T => (opts.lang === "en" ? en : zh);
  const rand = rng(20270122);
  const hex = (n = 48) => Array.from({ length: n * 2 }, () => Math.floor(rand() * 16).toString(16)).join("");
  const handlers = new Set<EventHandler>();
  const emit = <E extends keyof Events>(event: E, data: Events[E]) => {
    for (const h of handlers) h(event, data);
  };

  const accounts: Acct[] = [
    { name: "zhongchu", address: hex(), password: MOCK_PASSWORD, unlocked: false },
    { name: "trader-li", address: hex(), password: MOCK_PASSWORD, unlocked: false },
  ];
  const outsiders = { bank: hex(), auditor: hex(), buyer: hex() };
  const chain = new Map<string, Chain>([
    [accounts[0]!.address, { balance: 1_250_000_000n, nonce: 6, registered: true }],
    [accounts[1]!.address, { balance: 320_500_000n, nonce: 2, registered: true }],
    [outsiders.bank, { balance: 9_000_000_000n, nonce: 40, registered: true }],
    [outsiders.auditor, { balance: 12_000_000n, nonce: 1, registered: true }],
    [outsiders.buyer, { balance: 0n, nonce: 0, registered: false }],
  ]);
  const state = (addr: string): Chain => {
    let c = chain.get(addr);
    if (!c) chain.set(addr, (c = { balance: 0n, nonce: 0, registered: false }));
    return c;
  };

  let settings: Settings = {
    rpc_url: "http://127.0.0.1:8545",
    explorer_url: "http://127.0.0.1:8088",
    auto_lock_minutes: 10,
    theme: "dark",
    lang: opts.lang ?? "",
    omit_slhdsa: false,
  };
  // 两秒一块。演示数据里最早的记录在十小时前（一万八千块之前），起始高度要比它大。
  let height = 21_284;
  const t0 = Date.now();
  const status = (): NodeStatus => ({
    chain_id: "rwa-demo-1",
    genesis_hash: "02ff152c0fdc7f12fa169e5eb2f38b96857d6fe767d044f4775b05953d6bbcab8da6bf2dbad59ed84200335b27ec3b63",
    height,
    block_id: hex(),
    state_root: hex(),
    time_ms: Date.now(),
    mempool_txs: 0,
    mempool_bytes: 0,
    validators: 4,
    peers: 3,
  });

  const assets = new Map<string, WalletAsset>();
  const history = new Map<string, HistoryStep[]>();
  const docs = new Map<string, { document: unknown; files?: FileInfo[] }>();
  const activity: Activity[] = [];
  let contacts: Contact[] = [
    { address: outsiders.bank, label: say("浦东发展银行 质押部", "Harbour Bank Collateral"), verified: true, note: say("合同附件里的地址", "From the contract appendix"), updated_ms: t0 - 86400_000 * 3 },
    { address: outsiders.auditor, label: say("立信审计", "Northgate Audit"), verified: true, updated_ms: t0 - 86400_000 * 2 },
    { address: outsiders.buyer, label: say("新客户 王经理", "New client, Mr. Wang"), verified: false, note: say("微信里发来的，还没核对", "Received by chat, not checked yet"), updated_ms: t0 - 3600_000 },
  ];

  const sigsFor = (tier: Tier) => (tier === "dual" ? [ML, SLH] : [ML]);
  const sizeOf = (kind: keyof typeof BODY_BYTES, algs: string[]) =>
    BODY_BYTES[kind] + algs.reduce((n, a) => n + (SIG_BYTES[a] ?? 0), 0);

  function seedAsset(issuer: Acct, holder: string, days: number, ageMin: number, doc: unknown, moves: string[] = [], redeemed = false, files: FileInfo[] = []) {
    const id = hex();
    const tier: Tier = days >= PARAMS.dual_sig_min_days ? "dual" : "single";
    const algs = sigsFor(tier);
    const steps: HistoryStep[] = [];
    let cur = holder;
    let h = height - ageMin * 30;
    const push = (type: HistoryStep["type"], sender: string, to?: string) => {
      const kind = type === "ISSUE" ? "issue" : type === "TRANSFER" ? "transfer" : "redeem";
      steps.push({
        version: steps.length, txid: hex(), type, sender, sig_algs: algs, size: sizeOf(kind, algs),
        height: h, index: 0, to, time_ms: t0 - (height - h) * 2000,
      });
      h += 40;
    };
    push("ISSUE", issuer.address, holder);
    for (const to of moves) {
      push("TRANSFER", cur, to);
      cur = to;
    }
    if (redeemed) push("REDEEM", cur);
    const recipients = [issuer.address, holder, ...moves].filter((v, i, a) => a.indexOf(v) === i);
    assets.set(id, {
      id, height, issuer: issuer.address, holder: cur, commitment: hex(), retention_days: days, policy_version: 1,
      tier, required_sigs: algs, status: redeemed ? "redeemed" : "active", version: steps.length - 1,
      package: `~/.rwa/packages/${id}.json`, recipients,
    });
    history.set(id, steps);
    docs.set(id, { document: files.length ? { ...(doc as object), attachments: files } : doc, files: files.length ? files : undefined });
    return id;
  }

  /** 一张按模板填的仓单。 */
  const receipt = (number: string, goods: Record<string, string>, storage: Record<string, string>, more: object = {}) => ({
    schema: "eondeed/warehouse-receipt/1",
    receipt: { number, issue_date: "2026-12-18", issue_place: say("上海", "Shanghai"), contract_date: "2026-12-01", contract_no: "SA-2026-0412" },
    operator: { name: say("远洋仓储有限公司", "Farway Storage Ltd"), address: say("上海市洋山港示例路 1 号", "1 Example Road, Yangshan Port, Shanghai") },
    depositor: { name: say("示例金属贸易有限公司", "Sample Metals Trading Ltd"), address: say("上海市示例大道 200 号", "200 Sample Avenue, Shanghai") },
    goods,
    storage: { address: say("上海市洋山港示例路 1 号", "1 Example Road, Yangshan Port, Shanghai"), ...storage },
    ...more,
  });

  const [zc, li] = accounts as [Acct, Acct];
  const reportFiles = [say("质检报告.pdf", "inspection-report.pdf"), say("入库照片.jpg", "intake-photo.jpg")].map(fakeFile);
  seedAsset(zc, li.address, 365, 300, receipt("WR-2026-0187", { name: say("电解铜", "Copper cathode"), spec: "Cu-CATH-1", quantity: "25.000", unit: "t", packaging: "bundle", pieces: "10", marks: "LOT 20261201", metering: "weighed", basis: "inspected", commingling: "separate", value: "1875000", currency: "CNY" }, { warehouse: say("3 号库", "Warehouse 3"), location: "A-12-04", start_date: "2026-12-15", end_date: "2027-06-15" }), [], false, reportFiles);
  seedAsset(zc, li.address, 3650, 220, receipt("WR-2026-0188", { name: say("铝锭", "Aluminium ingot"), spec: "Al99.70", quantity: "120.000", unit: "t" }, { location: "C-03-11" }, { extra: [{ label: say("备注", "Note"), value: say("长期质押", "Long-term pledge") }] }));
  seedAsset(zc, zc.address, 7300, 150, receipt("WR-2026-0189", { name: say("锌锭", "Zinc ingot"), spec: "Zn99.995", quantity: "60.000", unit: "t" }, { location: "B-07-02" }));
  // 后两张是没有按模板填的旧资料。
  seedAsset(zc, outsiders.bank, 5475, 400, say<Record<string, string>>({ 品名: "阴极镍", 数量: "12.000", 单位: "吨", 仓库: "上海洋山 3 号库" }, { Goods: "Nickel cathode", Quantity: "12.000", Unit: "t", Warehouse: "Yangshan No. 3, Shanghai" }), [], false);
  seedAsset(zc, li.address, 180, 600, say<Record<string, string>>({ 品名: "螺纹钢", 规格: "HRB400E Φ20", 数量: "300.000", 单位: "吨", 仓库: "杭州 5 号库" }, { Goods: "Steel rebar", Spec: "HRB400E Φ20", Quantity: "300.000", Unit: "t", Warehouse: "No. 5, Hangzhou" }), [outsiders.bank, li.address], true);

  const seedActivity = (a: Partial<Activity> & Pick<Activity, "kind" | "account" | "sender">, agoMin: number) => {
    const algs = a.sig_algs ?? [ML];
    const size = sizeOf(a.kind, algs);
    activity.push({
      txid: hex(), fee: String(PARAMS.base_fee + size), size, sig_algs: algs, time_ms: t0 - agoMin * 60_000,
      status: "confirmed", height: height - agoMin * 30, ...a,
    });
  };
  for (const [id, as] of assets) {
    if (as.issuer === zc.address) {
      const first = history.get(id)![0]!;
      seedActivity(
        { kind: "issue", account: zc.name, sender: zc.address, to: first.to, asset_id: id, tier: as.tier, sig_algs: as.required_sigs },
        Math.round((t0 - first.time_ms) / 60_000),
      );
    }
  }
  seedActivity({ kind: "pay", account: zc.name, sender: zc.address, to: outsiders.auditor, amount: "12000000" }, 95);
  seedActivity({ kind: "pay", account: li.name, sender: li.address, to: zc.address, amount: "4500000" }, 42);
  activity.sort((a, b) => b.time_ms - a.time_ms);

  if (opts.fresh) {
    accounts.length = 0;
    activity.length = 0;
  }

  setInterval(() => {
    height++;
    emit("chain.head", { connected: true, status: status() });
  }, PARAMS.block_interval_ms);

  // -------------------------------------------------------------------------

  const fail = (code: string, message: string, en: string): never => {
    throw new WalletError(code, message, en);
  };
  const find = (name: string): Acct => accounts.find((a) => a.name === name) ?? fail("not_found", `本机没有账户 "${name}"`, `No account named "${name}" on this computer`);
  const resolve = (v: string): string => {
    if (/^[0-9a-f]{96}$/.test(v)) return v;
    const a = accounts.find((x) => x.name === v);
    return a ? a.address : fail("invalid", `"${v}" 不是地址，本机也没有叫这个名字的账户`, `"${v}" is not an address or the name of an account on this computer`);
  };
  const entry = (a: Acct): KeyEntry => ({ name: a.name, address: a.address, unlocked: a.unlocked });
  const view = (addr: string): AccountView => {
    const c = state(addr);
    return { address: addr, height, nonce: c.nonce, pending_nonce: c.nonce, balance: c.balance.toString(), registered: c.registered };
  };
  const parseAmount = (s: string): bigint => {
    const m = /^(\d+)(?:\.(\d{1,6}))?\s*rwc$/i.exec(s.trim());
    if (m) return BigInt(m[1]!) * 1_000_000n + BigInt((m[2] ?? "").padEnd(6, "0") || "0");
    if (/^\d+$/.test(s.trim())) return BigInt(s.trim());
    return fail("invalid", "金额写法不对", "That amount isn't valid");
  };

  const issueIds = new Map<string, string>();

  /** 断线提交、但节点其实收到了的交易。 */
  const received = new Set<string>();

  interface Plan {
    preview: Preview;
    apply: (txid: string) => void;
  }

  function plan(req: TxRequest): Plan {
    const acc = find(req.from);
    const me = state(acc.address);
    if (req.kind !== "register" && !me.registered) fail("invalid", `账户 ${acc.name} 还没有登记公钥，请先登记`, `Account ${acc.name} hasn't registered its public keys. Register first.`);
    let algs = [ML];
    let to: string | undefined;
    let amount = 0n;
    let asset: WalletAsset | undefined;
    let assetId: string | undefined;
    let tier: Tier | undefined;
    let omits = false;
    let attached: FileInfo[] = [];
    let document: unknown;
    let docHash: string | undefined;
    switch (req.kind) {
      case "register":
        if (me.registered) fail("invalid", "这个账户已经登记过了", "This account is already registered");
        algs = [ML, SLH];
        break;
      case "pay":
        if (!req.to || !req.amount) fail("invalid", "收款方和金额都要填", "Enter a recipient and an amount");
        amount = parseAmount(req.amount!);
        if (amount === 0n) fail("invalid", "转账金额必须大于 0", "The amount must be greater than 0");
        to = resolve(req.to!);
        break;
      case "issue": {
        if (!req.to) fail("invalid", "没有填持有人", "No holder given");
        if (!req.days || req.days < 1 || req.days > 36500) fail("invalid", "存证天数必须在 1 到 36500 之间", "Retention must be between 1 and 36500 days");
        if (!req.doc || typeof req.doc !== "object") fail("invalid", "没有填仓单资料", "No receipt document given");
        attached = (req.files ?? []).map(fakeFile);
        document = attached.length ? { ...(req.doc as object), attachments: attached } : req.doc;
        docHash = hashOf(JSON.stringify(document));
        if (req.doc_hash && req.doc_hash !== docHash) fail("invalid", "确认之后附件有改动，没有签名。请返回重新核对", "The attachments changed after you reviewed them, so nothing was signed. Go back and check again");
        to = resolve(req.to!);
        if (to !== acc.address && !state(to).registered) fail("invalid", "持有人还没有登记公钥，无法把资料授权给他", "The holder hasn't registered public keys, so the document can't be shared with them");
        tier = req.days! >= PARAMS.dual_sig_min_days ? "dual" : "single";
        algs = sigsFor(tier);
        // 真的资产 ID 由发行人和 nonce 算出来，所以预览和提交时是同一个。
        assetId = issueIds.get(`${acc.address}:${me.nonce}`) ?? hex();
        issueIds.set(`${acc.address}:${me.nonce}`, assetId);
        break;
      }
      case "transfer":
      case "redeem": {
        asset = assets.get(req.asset_id ?? "") ?? fail("not_found", "仓单不存在。如果它刚签发，请等交易确认后再试", "Receipt not found. If it was just issued, wait for the transaction to be confirmed.");
        if (asset.status !== "active") fail("invalid", "仓单已核销，不能再转让或核销", "This receipt has been redeemed and can't be transferred or redeemed again");
        if (asset.holder !== acc.address) fail("invalid", `账户 ${acc.name} 不是这张仓单的当前持有人`, `Account ${acc.name} is not the current holder of this receipt`);
        assetId = asset.id;
        tier = asset.tier;
        algs = sigsFor(tier);
        if (tier === "dual" && req.omit_slhdsa) {
          algs = [ML];
          omits = true;
        }
        if (req.kind === "transfer") {
          if (!req.to) fail("invalid", "没有填受让人", "No transferee given");
          to = resolve(req.to!);
          if (to === acc.address) fail("invalid", "不能把仓单转给自己", "You can't transfer a receipt to yourself");
          if (!state(to).registered) fail("invalid", "受让人还没有登记公钥，不能接收仓单", "The transferee hasn't registered public keys and can't receive receipts");
        }
        break;
      }
    }
    const size = sizeOf(req.kind, algs);
    const fee = BigInt(PARAMS.base_fee + size + (req.kind === "register" ? PARAMS.register_fee : 0) + (req.tip ?? 0));
    const total = fee + amount;
    const preview: Preview = {
      kind: req.kind, type: req.kind.toUpperCase(), from: acc.name, sender: acc.address, to,
      amount: amount > 0n ? amount.toString() : undefined, nonce: me.nonce, fee: fee.toString(), size,
      sigs: algs.map((alg) => ({ alg, bytes: SIG_BYTES[alg] ?? 0 })), balance: me.balance.toString(),
      total: total.toString(), enough: me.balance >= total, asset_id: assetId, tier,
      retention_days: req.kind === "issue" ? req.days : asset?.retention_days,
      dual_sig_min_days: PARAMS.dual_sig_min_days, asset_version: asset?.version, omits_required_sig: omits || undefined,
      document, doc_hash: docHash, files: attached.length ? attached : undefined,
    };
    const waiting = activity.filter((a) => a.no_reply && a.sender === acc.address);
    // 节点收到的那种，确认之前就已经查得到。
    if (waiting.length) preview.unresolved = waiting.map((a) => ({ ...a, status: received.has(a.txid) && a.status === "unknown" ? "pending" : a.status }));
    const apply = (txid: string) => {
      me.balance -= total;
      me.nonce++;
      const step = (type: HistoryStep["type"], stepTo?: string): HistoryStep => ({
        version: 0, txid, type, sender: acc.address, sig_algs: algs, size, height, index: 0, to: stepTo, time_ms: Date.now(),
      });
      switch (req.kind) {
        case "register":
          me.registered = true;
          break;
        case "pay":
          state(to!).balance += amount;
          break;
        case "issue":
          assets.set(assetId!, {
            id: assetId!, height, issuer: acc.address, holder: to!, commitment: hex(), retention_days: req.days!, policy_version: 1,
            tier: tier!, required_sigs: algs, status: "active", version: 0,
            package: `~/.rwa/packages/${assetId}.json`, recipients: [...new Set([acc.address, to!])],
          });
          history.set(assetId!, [step("ISSUE", to)]);
          docs.set(assetId!, { document, files: attached.length ? attached : undefined });
          break;
        case "transfer": {
          const s = history.get(asset!.id)!;
          asset!.holder = to!;
          asset!.version++;
          s.push({ ...step("TRANSFER", to), version: asset!.version });
          break;
        }
        case "redeem": {
          const s = history.get(asset!.id)!;
          asset!.status = "redeemed";
          asset!.version++;
          s.push({ ...step("REDEEM"), version: asset!.version });
          break;
        }
      }
    };
    return { preview, apply };
  }

  async function send(req: TxRequest, id: number) {
    const acc = find(req.from);
    if (!acc.unlocked) fail("locked", `账户 ${acc.name} 已上锁，请先输入口令解锁`, `Account ${acc.name} is locked. Unlock it with its password first.`);
    const { preview: p, apply } = plan(req);
    if (!p.enough) fail("invalid", "余额不足", "Not enough balance");
    const algs = p.sigs.map((s) => s.alg);
    emit("tx.progress", { request_id: id, stage: "signing", sig_algs: algs });
    const signMs = algs.includes(SLH) ? 1150 : 240;
    await wait(signMs);
    emit("tx.progress", { request_id: id, stage: "signed", sign_ms: signMs, size: p.size });
    emit("tx.progress", { request_id: id, stage: "submitting" });
    await wait(260);
    const txid = hex();
    const act: Activity = {
      txid, kind: req.kind, account: acc.name, sender: acc.address, to: p.to, amount: p.amount, asset_id: p.asset_id,
      tier: p.tier, fee: p.fee, size: p.size, sig_algs: algs, time_ms: Date.now(), status: "pending",
    };
    if (p.omits_required_sig) {
      const message = "交易缺少仓单要求的签名：需要 ML-DSA-44 + SLH-DSA-SHA2-128s，只带了 ML-DSA-44";
      const en = "The transaction is missing a required signature: ML-DSA-44 + SLH-DSA-SHA2-128s needed, only ML-DSA-44 given";
      activity.unshift({ ...act, status: "rejected", error: message, error_en: en });
      fail("rejected", `节点拒绝了交易：${message}`, `The node rejected the transaction. ${en}`);
    }
    activity.unshift(act);
    const confirm = () =>
      setTimeout(() => {
        apply(txid);
        act.status = "confirmed";
        act.height = height;
        delete act.error;
        delete act.error_en;
        // 没被收到的那些用的是同一个序号，这一笔确认之后就不可能再上链了。
        for (const a of activity) {
          if (a.sender !== acc.address || a.status !== "unknown" || received.has(a.txid)) continue;
          Object.assign(a, { status: "rejected", no_reply: undefined, error: "没有上链：它的序号已经被另一笔交易用掉", error_en: "Not on chain: another transaction used its nonce" });
        }
        emit("tx.confirmed", { txid, status: "confirmed", height, kind: req.kind, account: acc.name, asset_id: p.asset_id });
      }, 2300);
    if (drop) {
      Object.assign(act, { status: "unknown", no_reply: true, error: "无法连接节点 http://127.0.0.1:8545: EOF", error_en: "Can't reach node http://127.0.0.1:8545: EOF" });
      if (drop === "received") {
        received.add(txid);
        confirm();
      }
      drop = null;
      fail("uncertain", `提交交易时连接出了问题，无法确定节点是否已经收到：${act.error}`, `The connection failed while submitting, so it isn't certain whether the node received the transaction: ${act.error_en}`);
    }
    // 提醒过了，结果也清楚的，以后不再提醒。
    for (const u of p.unresolved ?? []) {
      const a = activity.find((x) => x.txid === u.txid);
      if (a && u.status !== "unknown") delete a.no_reply;
    }
    confirm();
    return {
      txid, kind: req.kind, type: p.type, sender: acc.address, to: p.to, amount: p.amount, fee: p.fee, size: p.size,
      sig_algs: algs, sign_ms: signMs, status: "pending" as const, asset_id: p.asset_id, tier: p.tier,
      asset_version: p.asset_version, commitment: req.kind === "issue" ? hex() : undefined,
      package: req.kind === "issue" ? `~/.rwa/packages/${p.asset_id}.json` : undefined,
    };
  }

  const asset = (id: string): WalletAsset => {
    const a = assets.get(id) ?? fail("not_found", "仓单不存在。如果它刚签发，请等交易确认后再试", "Receipt not found. If it was just issued, wait for the transaction to be confirmed.");
    return { ...a, height };
  };

  const impl: { [M in Method]: (p: Methods[M][0], id: number) => Methods[M][1] | Promise<Methods[M][1]> } = {
    "app.info": () => ({ home: "~/.rwa", settings, min_password_len: 8, max_retention_days: 36500 }),
    "keys.list": () => accounts.map(entry),
    "keys.create": async ({ name, password }) => {
      if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$/.test(name)) fail("invalid", "账户名只能包含字母、数字、下划线和连字符，最长 32 个字符", "Account names can only use letters, digits, underscores and hyphens, up to 32 characters");
      if (password.length < 8) fail("invalid", "口令至少 8 个字符", "The password needs at least 8 characters");
      if (accounts.some((a) => a.name === name)) fail("invalid", `已经有一个叫 "${name}" 的账户`, `An account named "${name}" already exists`);
      await wait(500);
      const a: Acct = { name, address: hex(), password, unlocked: true };
      accounts.push(a);
      // 演示里新账户自带一点余额，好接着走登记。
      state(a.address).balance = 50_000_000n;
      return entry(a);
    },
    "keys.show": ({ name }) => ({
      ...entry(find(name)), mldsa44_bytes: 1312, slhdsa_sha2_128s_bytes: 32, mlkem768_bytes: 1184, file: `~/.rwa/keys/${name}.key.json`,
    }),
    "keys.export": ({ dest }) => ({ file: dest }),
    "session.unlock": async ({ name, password }) => {
      const a = find(name);
      await wait(350);
      if (password !== a.password) fail("bad_password", "口令不对，或者密钥文件已损坏", "Wrong password, or the key file is damaged");
      a.unlocked = true;
      return entry(a);
    },
    "session.lock": ({ name }) => {
      const names = accounts.filter((a) => a.unlocked && (!name || a.name === name)).map((a) => a.name);
      for (const a of accounts) if (names.includes(a.name)) a.unlocked = false;
      return { names };
    },
    "session.touch": () => ({}),
    "chain.status": () => ({ status: status(), params: PARAMS, rpc_url: settings.rpc_url }),
    "account.get": ({ account }) => view(resolve(account)),
    "tx.preview": (req) => plan(req).preview,
    "tx.send": (req, id) => send(req, id),
    "asset.list": ({ account }) => {
      const addr = resolve(account);
      const all = [...assets.values()].reverse().map((a) => ({ ...a, height }));
      return {
        held: all.filter((a) => a.holder === addr),
        issued: all.filter((a) => a.issuer === addr && a.holder !== addr),
        truncated: false,
      };
    },
    "asset.get": ({ id }) => asset(id),
    "asset.history": ({ id }) => history.get(id) ?? fail("not_found", "仓单不存在", "Receipt not found"),
    "asset.audit": async ({ asset_id, file, out }) => {
      const id = asset_id ?? [...assets.keys()][0]!;
      const a = asset(id);
      const steps = history.get(id)!;
      await wait(file ? 500 : 900);
      const audited = steps.map((s) => ({
        version: s.version, type: s.type, txid: s.txid, sender: s.sender, holder_after: s.to ?? s.sender,
        sig_algs: s.sig_algs, height: s.height, time_ms: s.time_ms, size: s.size,
        sig_bytes: s.sig_algs.reduce((n, x) => n + (SIG_BYTES[x] ?? 0), 0),
      }));
      return {
        valid: true, asset: a, steps: audited, tx_bytes: audited.reduce((n, s) => n + s.size, 0),
        sig_bytes: audited.reduce((n, s) => n + s.sig_bytes, 0), state_root: hex(),
        anchor: file
          ? `节点 ${settings.rpc_url}（${steps.length + 1} 个区块头逐个比对一致）`
          : `节点 ${settings.rpc_url}（证据刚从它取得，共 ${steps.length + 1} 个区块头）`,
        anchor_en: file
          ? `Node ${settings.rpc_url} (all ${steps.length + 1} block headers compared and matched)`
          : `Node ${settings.rpc_url} (evidence just fetched from it, ${steps.length + 1} block headers)`,
        headers: steps.length + 1, out,
      };
    },
    "doc.verify": async ({ asset_id, as: who, out, files_dir }) => {
      const acc = find(who);
      if (!acc.unlocked) fail("locked", `账户 ${acc.name} 已上锁，请先输入口令解锁`, `Account ${acc.name} is locked. Unlock it with its password first.`);
      const a = asset(asset_id ?? [...assets.keys()][0]!);
      if (!a.recipients?.includes(acc.address)) fail("invalid", `账户 ${acc.name} 不在这份资料包的授权名单里，解不开它`, `Account ${acc.name} isn't on this package's access list, so it can't open it`);
      await wait(600);
      return {
        valid: true, asset: a, commitment: a.commitment, state_root: hex(),
        anchor: `节点 ${settings.rpc_url} 上高度 ${height} 的区块头`,
        anchor_en: `Block header at height ${height} on node ${settings.rpc_url}`, ...docs.get(a.id)!, package: a.package ?? "", out,
        saved_files: files_dir ? docs.get(a.id)!.files?.map((f) => `${files_dir}/${f.name}`) : undefined,
      };
    },
    "doc.grant": async ({ asset_id, as: who, to }) => {
      const acc = find(who);
      if (!acc.unlocked) fail("locked", `账户 ${acc.name} 已上锁，请先输入口令解锁`, `Account ${acc.name} is locked. Unlock it with its password first.`);
      const a = assets.get(asset_id ?? "") ?? fail("not_found", "本机没有这张仓单的资料包", "The document package for this receipt isn't on this computer");
      const addr = resolve(to);
      if (a.recipients?.includes(addr)) fail("invalid", "这个账户已经在授权名单里", "This account already has access");
      if (!state(addr).registered) fail("invalid", "对方还没有登记公钥", "The other account hasn't registered public keys");
      await wait(400);
      a.recipients = [...(a.recipients ?? []), addr];
      return { package: a.package ?? "", asset_id: a.id, granted_to: addr, recipients: a.recipients };
    },
    "proof.get": async ({ account, asset_id, out }) => {
      await wait(300);
      const base = { valid: true, height, state_root: hex(), exists: true, proof_bytes: 1184, file: out };
      if (account) {
        const addr = resolve(account);
        return { ...base, address: addr, account: view(addr) };
      }
      return { ...base, asset_id, asset: asset(asset_id ?? "") };
    },
    "proof.verify": async ({ file }) => {
      await wait(300);
      const a = asset([...assets.keys()][1]!);
      return {
        valid: true, asset_id: a.id, asset: a, height: height - 12, state_root: hex(), exists: true, proof_bytes: 1184,
        anchor: `节点 ${settings.rpc_url} 上高度 ${height - 12} 的区块头`,
        anchor_en: `Block header at height ${height - 12} on node ${settings.rpc_url}`, file,
      };
    },
    "book.list": () => [...contacts].sort((a, b) => a.label.localeCompare(b.label, "zh")),
    "book.put": (c) => {
      if (!c.label.trim()) fail("invalid", "名字不能为空，也不能超过 40 个字", "The name can't be empty or longer than 40 characters");
      const next: Contact = { ...c, label: c.label.trim(), updated_ms: Date.now() };
      contacts = [...contacts.filter((x) => x.address !== c.address), next];
      return next;
    },
    "book.remove": ({ address }) => {
      contacts = contacts.filter((c) => c.address !== address);
      return {};
    },
    "activity.list": ({ account, limit }) => activity.filter((a) => !account || a.account === account).slice(0, limit ?? 200),
    "settings.get": () => settings,
    "settings.set": (next) => (settings = next),
  };

  let nextId = 1;
  return {
    kind: "mock",
    async call(method, params, opts?: SendOptions) {
      const id = nextId++;
      opts?.onRequestId?.(id);
      await wait(60);
      // 返回的是副本：真的后台每次都是新解出来的 JSON。
      const out = await (impl[method] as (p: unknown, id: number) => unknown)(params ?? {}, id);
      return structuredClone(out) as never;
    },
    subscribe(handler) {
      handlers.add(handler);
      queueMicrotask(() => handler("chain.head", { connected: true, status: status() }));
      return () => handlers.delete(handler);
    },
    pickSavePath: async (defaultName) => `~/Documents/${defaultName}`,
    pickOpenPath: async () => say("~/Documents/示例文件.json", "~/Documents/example.json"),
    pickOpenPaths: async () => [say("~/Documents/质检报告.pdf", "~/Documents/inspection-report.pdf"), say("~/Documents/入库照片.jpg", "~/Documents/intake-photo.jpg")],
    pickFolder: async () => "~/Downloads",
    openExternal: async (url) => {
      window.open(url, "_blank", "noopener");
    },
  };
}
