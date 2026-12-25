// 演示数据：一条在浏览器里生成的假链，接口与 rwascan 完全一样。
// 只用于没有节点时开发界面和跑界面测试，页面上会明确标出“演示数据”。

import type { Api, AssetQuery, TxQuery } from "./client";
import { ApiError } from "./client";
import type {
  AccountDetail,
  AssetDetail,
  AssetRow,
  AssetStep,
  BlockDetail,
  BlockRow,
  ChainParams,
  ConsensusState,
  NodeInfo,
  Page,
  PageParams,
  Params,
  StreamHandlers,
  Summary,
  Totals,
  TxDetail,
  TxRow,
  TxType,
} from "./types";

export interface MockOptions {
  /** 随机种子。同一个种子生成同一条链。 */
  seed?: number;
  /** 预先生成多少个区块。 */
  blocks?: number;
  /** 是否每隔 intervalMs 再出一个块。 */
  live?: boolean;
  intervalMs?: number;
  /** 最新一块的时间，默认是现在。 */
  now?: number;
}

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";
const ML_BYTES = 2420;
const SLH_BYTES = 7856;
// 一份提交证书里每个验证者占的字节数：地址加一个 ML-DSA-65 签名。
const COMMIT_SIG_BYTES = 48 + 3309 + 6;

function mulberry32(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

interface Acct {
  address: string;
  balance: bigint;
  nonce: number;
  registered: boolean;
}

interface AssetState extends AssetRow {
  steps: AssetStep[];
}

const PARAMS: Params = {
  base_fee: 1000,
  register_fee: 10000,
  block_reward: 1_000_000,
  max_block_bytes: 2 << 20,
  max_tx_bytes: 16 << 10,
  block_interval_ms: 2000,
  dual_sig_min_days: 3650,
};

const DAYS = [90, 180, 365, 365, 730, 1825, 3650, 3650, 5475, 7300];

export function createMockApi(opts: MockOptions = {}): Api {
  const rand = mulberry32(opts.seed ?? 7);
  const interval = opts.intervalMs ?? PARAMS.block_interval_ms;
  const preload = opts.blocks ?? 90;
  const end = opts.now ?? Date.now();

  const hex = (n = 96) => {
    let s = "";
    while (s.length < n) s += Math.floor(rand() * 0x100000000).toString(16).padStart(8, "0");
    return s.slice(0, n);
  };
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(rand() * xs.length)] as T;

  const genesis = hex();
  const validators = Array.from({ length: 4 }, () => ({ operator: hex(), consensus_pubkey: hex(64), power: 1 }));
  const accounts = new Map<string, Acct>();
  const newAcct = (balance: bigint, registered = true): Acct => {
    const a = { address: hex(), balance, nonce: 0, registered };
    accounts.set(a.address, a);
    return a;
  };
  for (const v of validators) accounts.set(v.operator, { address: v.operator, balance: 0n, nonce: 0, registered: true });
  const issuers = [newAcct(5_000_000_000n), newAcct(5_000_000_000n)];
  const holders = Array.from({ length: 6 }, () => newAcct(1_000_000_000n));
  const everyone = [...issuers, ...holders];

  const blocks: BlockRow[] = [];
  const txs: TxRow[] = [];
  const byAddr = new Map<string, number[]>();
  const assets: AssetState[] = [];
  const assetIds = new Map<string, AssetState>();
  const proposed = new Map<string, number>();
  const signed = new Map<string, number>();
  const totals: Totals = {
    txs: 0,
    tx_bytes: 0,
    by_type: {},
    bytes_by_type: {},
    single_txs: 0,
    dual_txs: 0,
    single_bytes: 0,
    dual_bytes: 0,
    sig_bytes: {},
    fees: "0",
    assets: 0,
    assets_active: 0,
    assets_redeemed: 0,
    assets_single: 0,
    assets_dual: 0,
    addresses: 0,
  };
  let fees = 0n;

  function addTx(blk: BlockRow, type: TxType, sender: Acct, dual: boolean, extra: Partial<TxRow>, payloadBytes: number): TxRow {
    const size = 118 + payloadBytes + ML_BYTES + 6 + (dual ? SLH_BYTES + 6 : 0);
    const fee = BigInt(PARAMS.base_fee + size + (type === "REGISTER" ? PARAMS.register_fee : 0));
    const row: TxRow = {
      seq: txs.length,
      txid: hex(),
      type,
      sender: sender.address,
      nonce: sender.nonce++,
      fee: fee.toString(),
      size,
      sig_algs: dual ? [ML, SLH] : [ML],
      height: blk.height,
      index: blk.tx_count,
      time_ms: blk.time_ms,
      ...extra,
    };
    sender.balance -= fee;
    fees += fee;
    txs.push(row);
    for (const a of new Set([row.sender, row.to].filter((x): x is string => !!x))) {
      const list = byAddr.get(a) ?? [];
      list.push(row.seq);
      byAddr.set(a, list);
    }
    blk.tx_count++;
    blk.tx_bytes += size;
    blk.sig_bytes[ML] = (blk.sig_bytes[ML] ?? 0) + ML_BYTES;
    totals.sig_bytes[ML] = (totals.sig_bytes[ML] ?? 0) + ML_BYTES;
    if (dual) {
      blk.dual_txs++;
      blk.sig_bytes[SLH] = (blk.sig_bytes[SLH] ?? 0) + SLH_BYTES;
      totals.sig_bytes[SLH] = (totals.sig_bytes[SLH] ?? 0) + SLH_BYTES;
      totals.dual_txs++;
      totals.dual_bytes += size;
    } else {
      blk.single_txs++;
      totals.single_txs++;
      totals.single_bytes += size;
    }
    totals.txs++;
    totals.tx_bytes += size;
    totals.by_type[type] = (totals.by_type[type] ?? 0) + 1;
    totals.bytes_by_type[type] = (totals.bytes_by_type[type] ?? 0) + size;
    return row;
  }

  function step(a: AssetState, tx: TxRow, to?: string): void {
    a.steps.push({
      version: a.version,
      txid: tx.txid,
      type: tx.type as AssetStep["type"],
      from: tx.sender,
      to,
      sig_algs: tx.sig_algs,
      size: tx.size,
      fee: tx.fee,
      height: tx.height,
      time_ms: tx.time_ms,
    });
    a.updated_height = tx.height;
    a.updated_time_ms = tx.time_ms;
  }

  function makeBlock(timeMs: number): BlockRow {
    const height = blocks.length + 1;
    const prev = blocks[blocks.length - 1];
    const proposer = (validators[(height - 1) % validators.length] as (typeof validators)[number]).operator;
    const signers = rand() < 0.12 ? 3 : 4;
    const blk: BlockRow = {
      height,
      id: hex(),
      time_ms: timeMs,
      proposer,
      tx_count: 0,
      tx_bytes: 0,
      block_bytes: 0,
      last_commit_bytes: prev ? 60 + prev.signers * COMMIT_SIG_BYTES : 0,
      interval_ms: prev ? timeMs - prev.time_ms : 0,
      round: rand() < 0.05 ? 1 : 0,
      signers,
      power: signers,
      total_power: 4,
      single_txs: 0,
      dual_txs: 0,
      sig_bytes: {},
    };
    proposed.set(proposer, (proposed.get(proposer) ?? 0) + 1);
    validators.slice(0, signers).forEach((v) => signed.set(v.operator, (signed.get(v.operator) ?? 0) + 1));
    (accounts.get(proposer) as Acct).balance += BigInt(PARAMS.block_reward);

    const n = rand() < 0.3 ? 0 : 1 + Math.floor(rand() * 5);
    for (let i = 0; i < n; i++) {
      const roll = rand();
      const active = assets.filter((a) => a.status === "active");
      if (roll < 0.3) {
        const from = pick(everyone);
        const to = pick(everyone.filter((a) => a !== from));
        const amount = BigInt(1 + Math.floor(rand() * 400)) * 250_000n;
        from.balance -= amount;
        to.balance += amount;
        addTx(blk, "PAY", from, false, { to: to.address, amount: amount.toString() }, 58);
      } else if (roll < 0.6 || active.length === 0) {
        const issuer = pick(issuers);
        const holder = pick(holders);
        const days = pick(DAYS);
        const dual = days >= PARAMS.dual_sig_min_days;
        const id = hex();
        const tx = addTx(blk, "ISSUE", issuer, dual, { to: holder.address, asset_id: id }, 104);
        const a: AssetState = {
          seq: assets.length,
          id,
          issuer: issuer.address,
          holder: holder.address,
          commitment: hex(),
          retention_days: days,
          tier: dual ? "dual" : "single",
          required_sigs: dual ? [ML, SLH] : [ML],
          status: "active",
          version: 0,
          issued_height: height,
          issued_time_ms: timeMs,
          updated_height: height,
          updated_time_ms: timeMs,
          steps: [],
        };
        step(a, tx, holder.address);
        assets.push(a);
        assetIds.set(id, a);
        totals.assets++;
        totals.assets_active++;
        if (dual) totals.assets_dual++;
        else totals.assets_single++;
      } else if (roll < 0.88 && active.length > 0) {
        const a = pick(active);
        const from = accounts.get(a.holder) as Acct;
        const to = pick(holders.filter((h) => h.address !== a.holder));
        const tx = addTx(blk, "TRANSFER", from, a.tier === "dual", { to: to.address, asset_id: a.id }, 108);
        a.version++;
        a.holder = to.address;
        step(a, tx, to.address);
      } else if (active.length > 0) {
        const a = pick(active);
        const from = accounts.get(a.holder) as Acct;
        const tx = addTx(blk, "REDEEM", from, a.tier === "dual", { asset_id: a.id }, 58);
        a.version++;
        a.status = "redeemed";
        step(a, tx);
        totals.assets_active--;
        totals.assets_redeemed++;
      }
    }
    blk.block_bytes = 420 + blk.tx_bytes + blk.last_commit_bytes;
    blocks.push(blk);
    totals.fees = fees.toString();
    totals.addresses = byAddr.size;
    return blk;
  }

  for (let i = 0; i < preload; i++) makeBlock(end - (preload - 1 - i) * interval);

  // ---- 查询 ----

  const head = () => blocks[blocks.length - 1] as BlockRow;
  const limitOf = (q?: PageParams) => Math.min(Math.max(q?.limit ?? 25, 1), 200);
  const notFound = () => new ApiError(404, "not_found", "未找到");
  const settle = <T>(make: () => T): Promise<T> =>
    new Promise((resolve, reject) => {
      try {
        resolve(structuredClone(make()));
      } catch (e) {
        reject(e);
      }
    });

  function pageDesc<T extends { seq: number }>(all: T[], q: PageParams | undefined, keep: (t: T) => boolean): Page<T> {
    const limit = limitOf(q);
    const items: T[] = [];
    let total = 0;
    let next: number | undefined;
    for (let i = all.length - 1; i >= 0; i--) {
      const t = all[i] as T;
      if (!keep(t)) continue;
      total++;
      if (q?.before !== undefined && t.seq >= q.before) continue;
      if (items.length === limit) {
        next ??= (items[limit - 1] as T).seq;
        continue;
      }
      items.push(t);
    }
    return next === undefined ? { items, total } : { items, total, next_before: next };
  }

  function consensus(i: number): ConsensusState {
    const h = head();
    const phase = Math.min(0.999, Math.max(0, (Date.now() - h.time_ms) / interval));
    // 和真的节点一样，先等到出块时间，再提议和投票。
    const at = Math.floor(phase * 8) - 4;
    const stepName = at < 0 ? "new-height" : ((["propose", "prevote", "precommit", "commit"] as const)[at] ?? "commit");
    return {
      height: h.height + 1,
      round: 0,
      step: stepName,
      proposer: (validators[h.height % validators.length] as (typeof validators)[number]).operator,
      locked_round: at >= 2 ? 0 : -1,
      locked_block: at >= 2 ? h.id : "0".repeat(96),
      valid_round: at >= 2 ? 0 : -1,
      valid_block: at >= 2 ? h.id : "0".repeat(96),
      prevote_power: at >= 2 ? 4 : at === 1 ? 2 : 0,
      precommit_power: at >= 3 ? 4 : at === 2 ? 2 : 0,
      total_power: 4,
      validator: (validators[i] as (typeof validators)[number]).operator,
    };
  }

  const subscribers = new Set<StreamHandlers>();
  let timer: ReturnType<typeof setInterval> | undefined;

  const api: Api = {
    summary: () =>
      settle((): Summary => {
        const h = head();
        const recent = blocks.slice(-31);
        const span = h.time_ms - (recent[0] as BlockRow).time_ms;
        const recentTxs = recent.slice(1).reduce((n, b) => n + b.tx_count, 0);
        return {
          chain_id: "rwa-demo-1",
          genesis_hash: genesis,
          epoch: 1,
          height: h.height,
          indexed: h.height,
          block_id: h.id,
          state_root: hex(),
          time_ms: h.time_ms,
          mempool_txs: Math.floor(rand() * 6),
          mempool_bytes: Math.floor(rand() * 30000),
          validators: validators.length,
          peers: validators.length - 1,
          avg_interval_ms: span > 0 ? span / (recent.length - 1) : 0,
          tps: span > 0 ? (recentTxs * 1000) / span : 0,
          params: PARAMS,
          totals,
        };
      }),

    blocks: (q) =>
      settle(() => {
        const limit = limitOf(q);
        const top = q?.before !== undefined && q.before > 0 ? Math.min(q.before - 1, blocks.length) : blocks.length;
        const items: BlockRow[] = [];
        let h = top;
        for (; h >= 1 && items.length < limit; h--) items.push(blocks[h - 1] as BlockRow);
        return h >= 1 ? { items, next_before: h + 1 } : { items };
      }),

    block: (ref) =>
      settle((): BlockDetail => {
        const b = /^\d+$/.test(String(ref)) ? blocks[Number(ref) - 1] : blocks.find((x) => x.id === ref);
        if (!b) throw notFound();
        const prev = blocks[b.height - 2];
        const inBlock = txs.filter((t) => t.height === b.height);
        return {
          id: b.id,
          header: {
            version: 1,
            chain_id: "rwa-demo-1",
            height: b.height,
            time_ms: b.time_ms,
            prev_hash: prev ? prev.id : genesis,
            tx_root: hex(),
            state_root: hex(),
            validators_hash: genesis,
            next_validators_hash: genesis,
            last_commit_hash: hex(),
            proposer: b.proposer,
          },
          tx_count: b.tx_count,
          tx_bytes: b.tx_bytes,
          block_bytes: b.block_bytes,
          last_commit_bytes: b.last_commit_bytes,
          txids: inBlock.map((t) => t.txid),
          commit: {
            round: b.round,
            signers: validators.slice(0, b.signers).map((v) => v.operator),
            power: b.power,
            total_power: b.total_power,
          },
          indexed: true,
          interval_ms: b.interval_ms,
          single_txs: b.single_txs,
          dual_txs: b.dual_txs,
          sig_bytes: b.sig_bytes,
          txs: inBlock,
        };
      }),

    txs: (q: TxQuery = {}) =>
      settle(() => {
        const type = q.type?.toUpperCase();
        const mine = q.addr ? new Set(byAddr.get(q.addr) ?? []) : undefined;
        const page = pageDesc(txs, q, (t) => (!type || t.type === type) && (!mine || mine.has(t.seq)));
        delete page.total;
        return page;
      }),

    tx: (id) =>
      settle((): TxDetail => {
        const t = txs.find((x) => x.txid === id);
        if (!t) throw notFound();
        const b = blocks[t.height - 1] as BlockRow;
        const a = t.asset_id ? assetIds.get(t.asset_id) : undefined;
        const base = {
          txid: t.txid,
          wid: hex(),
          status: "confirmed" as const,
          sender: t.sender,
          nonce: t.nonce,
          fee: t.fee,
          size: t.size,
          sig_algs: t.sig_algs,
          height: t.height,
          index: t.index,
          block_id: b.id,
          block_tx_count: b.tx_count,
          inclusion_proof: Array.from({ length: Math.ceil(Math.log2(Math.max(b.tx_count, 1))) }, () => hex()),
          time_ms: t.time_ms,
        };
        const version = a?.steps.find((s) => s.txid === t.txid)?.version ?? 1;
        switch (t.type) {
          case "PAY":
            return { ...base, type: "PAY", payload: { to: t.to as string, amount: t.amount as string } };
          case "ISSUE":
            return {
              ...base,
              type: "ISSUE",
              payload: {
                asset_id: t.asset_id as string,
                holder: t.to as string,
                commitment: a?.commitment ?? hex(),
                retention_days: a?.retention_days ?? 365,
                tier: a?.tier ?? "single",
              },
            };
          case "TRANSFER":
            return {
              ...base,
              type: "TRANSFER",
              payload: { asset_id: t.asset_id as string, to: t.to as string, expected_version: version - 1 },
            };
          case "REDEEM":
            return { ...base, type: "REDEEM", payload: { asset_id: t.asset_id as string, expected_version: version - 1 } };
          default:
            return {
              ...base,
              type: "REGISTER",
              payload: { mldsa44: hex(64), slhdsa_sha2_128s: hex(64), mlkem768: hex(64) },
            };
        }
      }),

    account: (addr) =>
      settle((): AccountDetail => {
        const a = accounts.get(addr);
        const v = validators.find((x) => x.operator === addr);
        return {
          address: addr,
          height: head().height,
          nonce: a?.nonce ?? 0,
          pending_nonce: a?.nonce ?? 0,
          balance: (a?.balance ?? 0n).toString(),
          registered: a?.registered ?? false,
          keys: a?.registered ? { mldsa44: 1312, slhdsa_sha2_128s: 32, mlkem768: 1184 } : null,
          tx_count: byAddr.get(addr)?.length ?? 0,
          held: assets.filter((x) => x.holder === addr && x.status === "active").length,
          issued: assets.filter((x) => x.issuer === addr).length,
          ...(v ? { validator_power: v.power } : {}),
        };
      }),

    accountProof: (addr, height) =>
      settle(() => ({
        proof: { address: addr, height: height ?? head().height, state_root: hex(), value: hex(40), proof: {} },
        exists: accounts.has(addr),
        verified: true,
      })),

    assets: (q: AssetQuery = {}) =>
      settle(() =>
        pageDesc(
          assets.map(({ steps: _steps, ...row }) => row),
          q,
          (a) =>
            (!q.status || a.status === q.status) &&
            (!q.tier || a.tier === q.tier) &&
            (!q.issuer || a.issuer === q.issuer) &&
            (!q.holder || a.holder === q.holder),
        ),
      ),

    asset: (id, height) =>
      settle((): AssetDetail => {
        const a = assetIds.get(id);
        if (!a) throw notFound();
        const at = height ?? head().height;
        if (at < a.issued_height) throw notFound();
        // 回看历史高度时，记录取那个高度之前的最后一步。
        const past = a.steps.filter((s) => s.height <= at);
        const last = past[past.length - 1] as AssetStep;
        return {
          id: a.id,
          height: at,
          issuer: a.issuer,
          holder: last.type === "REDEEM" ? last.from : (last.to as string),
          commitment: a.commitment,
          retention_days: a.retention_days,
          policy_version: 1,
          tier: a.tier,
          required_sigs: a.required_sigs,
          status: last.type === "REDEEM" ? "redeemed" : "active",
          version: last.version,
          indexed: true,
          issued_height: a.issued_height,
          issued_time_ms: a.issued_time_ms,
          updated_height: a.updated_height,
          updated_time_ms: a.updated_time_ms,
          steps: a.steps,
        };
      }),

    assetProof: (id, height) =>
      settle(() => {
        if (!assetIds.has(id)) throw notFound();
        return {
          proof: { asset_id: id, height: height ?? head().height, state_root: hex(), value: hex(120), proof: {} },
          exists: true,
          verified: true,
        };
      }),

    validators: () =>
      settle(() => ({
        items: validators.map((v) => ({
          operator: v.operator,
          consensus_key_bytes: 1952,
          power: v.power,
          proposed: proposed.get(v.operator) ?? 0,
          signed: signed.get(v.operator) ?? 0,
        })),
        total_power: validators.length,
        blocks: blocks.length,
      })),

    nodes: () =>
      settle(() => ({
        items: validators.map((_, i): NodeInfo => {
          const h = head();
          const up = blocks.length * interval;
          return {
            name: `node${i}`,
            url: `http://127.0.0.1:${18545 + i}`,
            ok: true,
            latency_ms: 1 + i,
            status: {
              chain_id: "rwa-demo-1",
              genesis_hash: genesis,
              height: h.height,
              block_id: h.id,
              state_root: hex(),
              time_ms: h.time_ms,
              mempool_txs: 2,
              mempool_bytes: 9000,
              validators: 4,
              peers: 3,
            },
            consensus: consensus(i),
            net: {
              node_id: `12D3KooW${hex(36)}`,
              listen: [`/ip4/10.77.0.${10 + i}/tcp/26656`],
              peers: validators
                .map((_, j) => ({ id: `12D3KooW${hex(36)}`, addr: `/ip4/10.77.0.${10 + j}/tcp/26656`, connected: true, height: h.height }))
                .filter((_, j) => j !== i),
            },
            metrics: {
              uptime_ms: up,
              cpu_user_ms: Math.round(up * 0.04),
              cpu_sys_ms: Math.round(up * 0.01),
              cpus: 4,
              disk_bytes: 2_400_000 + totals.tx_bytes * 2,
              p2p_in_bytes: totals.tx_bytes * 3 + i * 4000,
              p2p_out_bytes: totals.tx_bytes * 3 + i * 3000,
              protocols: [
                { protocol: "consensus", in_bytes: blocks.length * 21000, out_bytes: blocks.length * 21000 },
                { protocol: "tx", in_bytes: totals.tx_bytes, out_bytes: totals.tx_bytes },
                { protocol: "sync", in_bytes: 0, out_bytes: 0 },
              ],
              sig_verify: [
                { alg: ML, count: totals.txs, total_us: totals.txs * 71 },
                { alg: SLH, count: totals.dual_txs, total_us: totals.dual_txs * 412 },
                { alg: "ML-DSA-65", count: blocks.length * 12, total_us: blocks.length * 12 * 108 },
              ],
              sigcache_size: totals.txs,
              sync_writes: blocks.length * 4,
              sync_ms: blocks.length * 9,
              sync_max_ms: 14,
              db_stalls: 0,
              db_stall_ms: 0,
            },
          };
        }),
      })),

    params: () => settle((): ChainParams => ({ chain_id: "rwa-demo-1", genesis_hash: genesis, params: PARAMS, validators })),

    search: (raw) =>
      settle(() => {
        const q = raw.trim().toLowerCase();
        if (/^\d+$/.test(q) && Number(q) >= 1 && Number(q) <= blocks.length) return { kind: "block" as const, ref: q, matches: [] };
        if (!/^[0-9a-f]+$/.test(q) || q.length < 4) return { kind: "" as const, ref: "", matches: [] };
        const matches = [
          ...assets.filter((a) => a.id.startsWith(q)).map((a) => ({ kind: "asset" as const, ref: a.id })),
          ...txs.filter((t) => t.txid.startsWith(q)).map((t) => ({ kind: "tx" as const, ref: t.txid })),
          ...blocks.filter((b) => b.id.startsWith(q)).map((b) => ({ kind: "block" as const, ref: String(b.height) })),
          ...[...accounts.keys()].filter((a) => a.startsWith(q)).map((a) => ({ kind: "address" as const, ref: a })),
        ].slice(0, 8);
        const only = matches.length === 1 ? matches[0] : undefined;
        if (only) return { kind: only.kind, ref: only.ref, matches };
        if (q.length === 96 && matches.length === 0) return { kind: "address" as const, ref: q, matches };
        return { kind: "" as const, ref: "", matches };
      }),

    series: (limit = 120) => settle(() => ({ items: blocks.slice(-limit) })),

    subscribe(h) {
      subscribers.add(h);
      queueMicrotask(() => h.onStatus?.(true));
      if (opts.live !== false && !timer) {
        timer = setInterval(() => {
          const b = structuredClone(makeBlock(Date.now()));
          for (const s of subscribers) s.onBlock?.(b);
        }, interval);
      }
      return () => {
        subscribers.delete(h);
        if (subscribers.size === 0 && timer) {
          clearInterval(timer);
          timer = undefined;
        }
      };
    },
  };
  return api;
}
