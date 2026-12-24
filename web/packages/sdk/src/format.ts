import { getLang, messages, plural } from "./i18n";
import { sdkText } from "./text";
import type { Amount, AssetStatus, Tier, TxType } from "./types";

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
  const m = messages(sdkText).ago;
  if (s < 2) return m.now;
  if (s < 60) return m.seconds(s);
  if (s < 3600) return m.minutes(Math.floor(s / 60));
  if (s < 86400) return m.hours(Math.floor(s / 3600));
  return m.days(Math.floor(s / 86400));
}

const pad = (n: number) => n.toString().padStart(2, "0");

export function formatTime(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatDuration(ms: number): string {
  const m = messages(sdkText).duration;
  if (ms < 1000) return m.ms(Math.round(ms));
  if (ms < 60_000) return m.s((ms / 1000).toFixed(ms < 10_000 ? 1 : 0));
  if (ms < 3_600_000) return m.minSec(Math.floor(ms / 60_000), Math.round((ms % 60_000) / 1000));
  if (ms < 86_400_000) return m.hourMin(Math.floor(ms / 3_600_000), Math.round((ms % 3_600_000) / 60_000));
  return m.dayHour(Math.floor(ms / 86_400_000), Math.round((ms % 86_400_000) / 3_600_000));
}

/** 存证天数的口语化说法：3650 天约 10 年。 */
export function retentionLabel(days: number): string {
  const zh = getLang() === "zh";
  if (days % 365 === 0) return zh ? `${days / 365} 年` : plural(days / 365, "year");
  if (days >= 365) return zh ? `${(days / 365).toFixed(1)} 年` : `${(days / 365).toFixed(1)} years`;
  return zh ? `${days} 天` : plural(days, "day");
}

export interface SigAlgInfo {
  /** 标准名称。 */
  name: string;
  /** 界面上用的短名。 */
  short: string;
  /** 签名长度（字节），固定值。 */
  sigBytes: number;
}

export const SIG_ALGS: Record<string, SigAlgInfo> = {
  "ML-DSA-44": { name: "ML-DSA-44", short: "ML-DSA-44", sigBytes: 2420 },
  "SLH-DSA-SHA2-128s": { name: "SLH-DSA-SHA2-128s", short: "SLH-DSA-128s", sigBytes: 7856 },
  "ML-DSA-65": { name: "ML-DSA-65", short: "ML-DSA-65", sigBytes: 3309 },
};

export function sigAlg(name: string): SigAlgInfo {
  return SIG_ALGS[name] ?? { name, short: name, sigBytes: 0 };
}

/** 一种签名算法在这条链上的用处。不认识的算法返回空串。 */
export function sigAlgRole(name: string): string {
  return (messages(sdkText).sigRole as Record<string, string>)[name] ?? "";
}

export function txTypeLabel(type: TxType | string): string {
  return (messages(sdkText).txType as Record<string, string>)[type] ?? type;
}

export function tierLabel(tier: Tier): string {
  return messages(sdkText).tier[tier];
}

export function statusLabel(status: AssetStatus): string {
  return messages(sdkText).status[status];
}

export const CONSENSUS_STEPS = ["propose", "prevote", "precommit", "commit"] as const;

export function consensusStepLabel(step: string): string {
  return (messages(sdkText).consensusStep as Record<string, string>)[step] ?? step;
}
