// 格式化函数和后端错误用到的文字。
import { plural, type Dict } from "./i18n";

const zh = {
  ago: {
    now: "刚刚",
    seconds: (n: number) => `${n} 秒前`,
    minutes: (n: number) => `${n} 分钟前`,
    hours: (n: number) => `${n} 小时前`,
    days: (n: number) => `${n} 天前`,
  },
  duration: {
    ms: (n: number) => `${n} 毫秒`,
    s: (n: string) => `${n} 秒`,
    minSec: (m: number, s: number) => `${m} 分 ${s} 秒`,
    hourMin: (h: number, m: number) => `${h} 小时 ${m} 分`,
    dayHour: (d: number, h: number) => `${d} 天 ${h} 小时`,
  },
  retention: { years: (n: string) => `${n} 年`, days: (n: number) => `${n} 天` },
  txType: { REGISTER: "登记", PAY: "转账", ISSUE: "签发", TRANSFER: "转让", REDEEM: "核销" },
  tier: { single: "单签", dual: "双签" },
  status: { active: "有效", redeemed: "已核销" },
  consensusStep: { "new-height": "等待开始", propose: "提议", prevote: "预投票", precommit: "预提交", commit: "确认", unknown: "未知阶段" },
  sigRole: {
    "ML-DSA-44": "每笔交易都带",
    "SLH-DSA-SHA2-128s": "长期仓单加签",
    "ML-DSA-65": "验证者共识投票",
  },
  api: {
    offline: "连不上浏览器后端",
    http: (status: number) => `请求失败（HTTP ${status}）`,
    notFound: "没有找到",
  },
};

const en: typeof zh = {
  ago: {
    now: "just now",
    seconds: (n) => `${n}s ago`,
    minutes: (n) => `${n} min ago`,
    hours: (n) => `${n} h ago`,
    days: (n) => `${plural(n, "day")} ago`,
  },
  duration: {
    ms: (n) => `${n} ms`,
    s: (n) => `${n} s`,
    minSec: (m, s) => `${m} min ${s} s`,
    hourMin: (h, m) => `${h} h ${m} min`,
    dayHour: (d, h) => `${d} d ${h} h`,
  },
  retention: { years: (n) => (n === "1" ? "1 year" : `${n} years`), days: (n) => plural(n, "day") },
  txType: { REGISTER: "Register", PAY: "Payment", ISSUE: "Issue", TRANSFER: "Transfer", REDEEM: "Redeem" },
  tier: { single: "Single-signed", dual: "Dual-signed" },
  status: { active: "Active", redeemed: "Redeemed" },
  consensusStep: { "new-height": "Waiting to start", propose: "Propose", prevote: "Prevote", precommit: "Precommit", commit: "Commit", unknown: "Unknown step" },
  sigRole: {
    "ML-DSA-44": "On every transaction",
    "SLH-DSA-SHA2-128s": "Added for long-term receipts",
    "ML-DSA-65": "Validator consensus votes",
  },
  api: {
    offline: "Can't reach the explorer backend",
    http: (status) => `Request failed (HTTP ${status})`,
    notFound: "Not found",
  },
};

export const sdkText: Dict<typeof zh> = { zh, en };

/**
 * rwascan 的错误说明是中文的。英文界面按错误码换成英文；
 * 参数错误的码都是 bad_request，再按原文细分。
 */
export const API_ERROR_EN: Record<string, string> = {
  not_found: "Not found",
  node_error: "The node returned an error",
  node_unreachable: "Can't reach the node",
  bad_request: "Invalid request",
  not_synced: "Not connected to a node yet",
  no_stream: "This connection doesn't support live updates",
  地址无效: "Invalid address",
  "交易 ID 无效": "Invalid transaction ID",
  "资产 ID 无效": "Invalid receipt ID",
};

/** 节点连不上时 rwascan 转来的原文里常见的几种。 */
export const NODE_ERROR_EN: readonly (readonly [RegExp, string])[] = [
  [/^(\S+) 内没有响应$/, "No response within $1"],
  [/^无法连接节点 (\S+): /, "Can't reach node $1: "],
  [/^节点返回了无法解析的响应（HTTP (\d+)）$/, "The node sent a response that couldn't be parsed (HTTP $1)"],
  [/^结果无法解析: /, "The result couldn't be parsed: "],
  [/节点上的链与已有索引接不上/, "The chain on the node doesn't match the existing index"],
];
