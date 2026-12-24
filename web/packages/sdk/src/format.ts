import type { Amount, TxType } from "./types";

export const UNITS_PER_RWC = 1_000_000n;

function toBig(v: Amount | bigint | number): bigint {
  return typeof v === "bigint" ? v : BigInt(v);
}

function group(digits: string): string {
  return digits.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

/** 把最小单位换算成 RWC：整数部分加千分位，小数去掉末尾的零。 */
export function formatAmount(units: Amount | bigint | number): string {
  const u = toBig(units);
  const whole = u / UNITS_PER_RWC;
  const frac = (u % UNITS_PER_RWC).toString().padStart(6, "0").replace(/0+$/, "");
  return frac ? `${group(whole.toString())}.${frac}` : group(whole.toString());
}

export function formatInt(n: number | bigint): string {
  return group(n.toString());
}

/** 字节数。1 KB 按 1,024 字节算，与论文里的口径一致。 */
export function formatBytes(n: number): string {
  if (n < 1024) return `${formatInt(n)} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10240 ? 2 : 1)} KB`;
  return `${(n / 1024 / 1024).toFixed(2)} MB`;
}

/** 中间截断的哈希：`3f9a2c1b…be0c21`。 */
export function shortHash(h: string, head = 8, tail = 6): string {
  return h.length <= head + tail + 1 ? h : `${h.slice(0, head)}…${h.slice(-tail)}`;
}

/** 把 96 位哈希按 48 位一行拆开，详情页完整显示用。 */
export function splitHash(h: string, width = 48): string[] {
  const out: string[] = [];
  for (let i = 0; i < h.length; i += width) out.push(h.slice(i, i + width));
  return out;
}

export function isHash(s: string): boolean {
  return /^[0-9a-f]{96}$/.test(s);
}

export function timeAgo(ms: number, now: number = Date.now()): string {
  const s = Math.max(0, Math.round((now - ms) / 1000));
  if (s < 2) return "刚刚";
  if (s < 60) return `${s} 秒前`;
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86400)} 天前`;
}

const pad = (n: number) => n.toString().padStart(2, "0");

export function formatTime(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatDuration(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} 毫秒`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)} 秒`;
  if (ms < 3_600_000) return `${Math.floor(ms / 60_000)} 分 ${Math.round((ms % 60_000) / 1000)} 秒`;
  if (ms < 86_400_000) return `${Math.floor(ms / 3_600_000)} 小时 ${Math.round((ms % 3_600_000) / 60_000)} 分`;
  return `${Math.floor(ms / 86_400_000)} 天 ${Math.round((ms % 86_400_000) / 3_600_000)} 小时`;
}

/** 存证天数的口语化说法：3650 天约 10 年。 */
export function retentionLabel(days: number): string {
  if (days % 365 === 0) return `${days / 365} 年`;
  if (days >= 365) return `${(days / 365).toFixed(1)} 年`;
  return `${days} 天`;
}

export interface SigAlgInfo {
  /** 标准名称。 */
  name: string;
  /** 界面上用的短名。 */
  short: string;
  /** 签名长度（字节），固定值。 */
  sigBytes: number;
  role: string;
}

export const SIG_ALGS: Record<string, SigAlgInfo> = {
  "ML-DSA-44": { name: "ML-DSA-44", short: "ML-DSA-44", sigBytes: 2420, role: "每笔交易都带" },
  "SLH-DSA-SHA2-128s": { name: "SLH-DSA-SHA2-128s", short: "SLH-DSA-128s", sigBytes: 7856, role: "长期仓单加签" },
  "ML-DSA-65": { name: "ML-DSA-65", short: "ML-DSA-65", sigBytes: 3309, role: "验证者共识投票" },
};

export function sigAlg(name: string): SigAlgInfo {
  return SIG_ALGS[name] ?? { name, short: name, sigBytes: 0, role: "" };
}

export const TX_TYPE_LABEL: Record<TxType, string> = {
  REGISTER: "登记",
  PAY: "转账",
  ISSUE: "签发",
  TRANSFER: "转让",
  REDEEM: "核销",
};

export const TIER_LABEL = { single: "单签", dual: "双签" } as const;
export const STATUS_LABEL = { active: "有效", redeemed: "已核销" } as const;

export const CONSENSUS_STEPS = ["propose", "prevote", "precommit", "commit"] as const;
export const CONSENSUS_STEP_LABEL: Record<string, string> = {
  propose: "提议",
  prevote: "预投票",
  precommit: "预提交",
  commit: "确认",
};
