// 共用组件的文字。
import { formatBytes, plural, type Dict } from "@eondeed/sdk";

const zh = {
  toLight: "切换到浅色主题",
  toDark: "切换到深色主题",
  copy: "复制",
  copied: "已复制",
  copyFailed: "复制失败",
  reload: "重新加载",
  loading: "正在加载",
  loadMore: "加载更早的",
  body: "交易正文",
  sigOf: (alg: string) => `${alg} 签名`,
  sizeTotal: (size: number, parts: string[]) => `共 ${formatBytes(size)}：${parts.join("，")}`,
  verb: { ISSUE: "签发", TRANSFER: "转让", REDEEM: "核销" },
  issuer: "发行人",
  end: "终点",
  redeemed: "已核销",
  holder: "持有人",
  currentHolder: "当前持有人",
  versionAfter: (v: number) => `这一步之后仓单的版本是 ${v}`,
  total: (size: number) => `共 ${formatBytes(size)}`,
  emptyBlock: (h: string) => `高度 ${h}，空块`,
  block: (h: string, n: number, bytes: number) => `高度 ${h}，${n} 笔交易，${formatBytes(bytes)}`,
};

const en: typeof zh = {
  toLight: "Switch to light theme",
  toDark: "Switch to dark theme",
  copy: "Copy",
  copied: "Copied",
  copyFailed: "Copy failed",
  reload: "Reload",
  loading: "Loading",
  loadMore: "Load older",
  body: "Transaction body",
  sigOf: (alg) => `${alg} signature`,
  sizeTotal: (size, parts) => `${formatBytes(size)} total: ${parts.join(", ")}`,
  verb: { ISSUE: "Issued", TRANSFER: "Transferred", REDEEM: "Redeemed" },
  issuer: "Issuer",
  end: "End",
  redeemed: "Redeemed",
  holder: "Holder",
  currentHolder: "Current holder",
  versionAfter: (v) => `Receipt version after this step: ${v}`,
  total: (size) => `${formatBytes(size)} total`,
  emptyBlock: (h) => `Height ${h}, empty block`,
  block: (h, n, bytes) => `Height ${h}, ${plural(n, "transaction")}, ${formatBytes(bytes)}`,
};

export const uiText: Dict<typeof zh> = { zh, en };
