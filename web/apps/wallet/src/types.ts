// 钱包后台（rwa serve --stdio）的接口类型，与 internal/walletapp 的 JSON 一一对应。
import type { Amount, AssetStatus, Hex, Lang, NodeStatus, Params, Tier } from "@eondeed/sdk";

export interface KeyEntry {
  name: string;
  address: Hex;
  unlocked: boolean;
}

export interface KeyDetail extends KeyEntry {
  mldsa44_bytes: number;
  slhdsa_sha2_128s_bytes: number;
  mlkem768_bytes: number;
  /** 加密密钥文件的位置。 */
  file: string;
}

export interface Settings {
  rpc_url: string;
  explorer_url: string;
  /** 闲置多少分钟自动上锁，0 表示不自动上锁。 */
  auto_lock_minutes: number;
  theme: "dark" | "light";
  /** 界面语言，空串表示跟随系统。 */
  lang: Lang | "";
  /** 演示开关：转让、核销时省略 SLH-DSA 签名。 */
  omit_slhdsa: boolean;
}

export interface AppInfo {
  home: string;
  settings: Settings;
  min_password_len: number;
  max_retention_days: number;
}

export interface ChainInfo {
  status: NodeStatus;
  params: Params;
  rpc_url: string;
}

export interface AccountView {
  address: Hex;
  height: number;
  nonce: number;
  pending_nonce: number;
  balance: Amount;
  registered: boolean;
}

export type TxKind = "register" | "pay" | "issue" | "transfer" | "redeem";

export interface TxRequest {
  kind: TxKind;
  from: string;
  to?: string;
  amount?: string;
  asset_id?: string;
  days?: number;
  doc?: unknown;
  /** 签发时要附上的文件在本机的位置。 */
  files?: string[];
  /** 摘要里给出的 Preview.doc_hash。带上它，附件在确认之后被改动过就不会签名。 */
  doc_hash?: Hex;
  tip?: number;
  omit_slhdsa?: boolean;
}

/** 资料里登记的一个附件。 */
export interface FileInfo {
  name: string;
  size: number;
  sha3_384: Hex;
}

export interface SigInfo {
  alg: string;
  bytes: number;
}

export interface Preview {
  kind: TxKind;
  type: string;
  from: string;
  sender: Hex;
  to?: Hex;
  amount?: Amount;
  nonce: number;
  fee: Amount;
  size: number;
  sigs: SigInfo[];
  balance: Amount;
  total: Amount;
  enough: boolean;
  asset_id?: Hex;
  tier?: Tier;
  retention_days?: number;
  dual_sig_min_days: number;
  /** 签发时将要承诺的整份资料，由后台给出。 */
  document?: unknown;
  doc_hash?: Hex;
  files?: FileInfo[];
  asset_version?: number;
  omits_required_sig?: boolean;
  /** 这个账户之前提交后没有等到答复的交易，status 是现在向节点问到的结果。用户看过之后才能签名。 */
  unresolved?: Activity[];
}

export interface Sent {
  txid: Hex;
  kind: TxKind;
  type: string;
  sender: Hex;
  to?: Hex;
  amount?: Amount;
  fee: Amount;
  size: number;
  sig_algs: string[];
  sign_ms: number;
  status: "pending";
  asset_id?: Hex;
  tier?: Tier;
  asset_version?: number;
  commitment?: Hex;
  package?: string;
}

export interface Confirmation {
  txid: Hex;
  status: "confirmed";
  height?: number;
  kind?: TxKind;
  account?: string;
  asset_id?: Hex;
}

export interface WalletAsset {
  id: Hex;
  height: number;
  issuer: Hex;
  holder: Hex;
  commitment: Hex;
  retention_days: number;
  policy_version: number;
  tier: Tier;
  required_sigs: string[];
  status: AssetStatus;
  version: number;
  /** 本机资料包的位置；没有时不出现。 */
  package?: string;
  recipients?: Hex[];
}

export interface AssetLists {
  held: WalletAsset[];
  issued: WalletAsset[];
  truncated: boolean;
}

export interface HistoryStep {
  version: number;
  txid: Hex;
  type: "ISSUE" | "TRANSFER" | "REDEEM";
  sender: Hex;
  sig_algs: string[];
  size: number;
  height: number;
  index: number;
  to?: Hex;
  time_ms: number;
}

export interface AuditStep {
  version: number;
  type: string;
  txid: Hex;
  sender: Hex;
  holder_after: Hex;
  sig_algs: string[];
  height: number;
  time_ms: number;
  size: number;
  sig_bytes: number;
}

export interface AuditResult {
  valid: boolean;
  asset: WalletAsset;
  steps: AuditStep[];
  tx_bytes: number;
  sig_bytes: number;
  state_root: Hex;
  anchor: string;
  anchor_en?: string;
  headers: number;
  out?: string;
}

export interface DocVerifyResult {
  valid: boolean;
  asset: WalletAsset;
  commitment: Hex;
  state_root: Hex;
  anchor: string;
  anchor_en?: string;
  document: unknown;
  /** 附件清单，每一个都已经核对过。 */
  files?: FileInfo[];
  package: string;
  out?: string;
  saved_files?: string[];
}

export interface DocGrantResult {
  package: string;
  asset_id: Hex;
  granted_to: Hex;
  recipients: Hex[];
}

export interface ProofInfo {
  valid: boolean;
  address?: Hex;
  asset_id?: Hex;
  height: number;
  state_root: Hex;
  exists: boolean;
  proof_bytes: number;
  anchor?: string;
  anchor_en?: string;
  account?: AccountView;
  asset?: WalletAsset;
  file?: string;
}

export interface Contact {
  address: Hex;
  label: string;
  verified: boolean;
  note?: string;
  updated_ms: number;
}

export type ActivityStatus = "pending" | "confirmed" | "rejected" | "unknown";

export interface Activity {
  txid: Hex;
  kind: TxKind;
  account: string;
  sender: Hex;
  to?: Hex;
  amount?: Amount;
  asset_id?: Hex;
  tier?: Tier;
  fee: Amount;
  size: number;
  sig_algs: string[];
  time_ms: number;
  status: ActivityStatus;
  height?: number;
  error?: string;
  /** 提交时没有得到节点的答复，后来的结果还没告诉过用户。 */
  no_reply?: boolean;
  error_en?: string;
}

export interface HeadEvent {
  connected: boolean;
  status?: NodeStatus;
  error?: string;
  error_en?: string;
}

export interface ProgressEvent {
  request_id: number;
  stage: "signing" | "signed" | "submitting";
  sig_algs?: string[];
  sign_ms?: number;
  size?: number;
}

/** 后台返回的错误。code 的取值见 internal/walletapp/service.go。 */
export class WalletError extends Error {
  constructor(
    readonly code: string,
    message: string,
    /** 英文说明。后台没有给时，英文界面也只能显示中文原文。 */
    readonly messageEn?: string,
  ) {
    super(message);
    this.name = "WalletError";
  }
}

/** 所有方法的参数和结果。 */
export interface Methods {
  "app.info": [void, AppInfo];
  "keys.list": [void, KeyEntry[]];
  "keys.create": [{ name: string; password: string }, KeyEntry];
  "keys.show": [{ name: string }, KeyDetail];
  "keys.export": [{ name: string; dest: string }, { file: string }];
  "session.unlock": [{ name: string; password: string }, KeyEntry];
  "session.lock": [{ name?: string }, { names: string[] }];
  "session.touch": [void, unknown];
  "chain.status": [void, ChainInfo];
  "account.get": [{ account: string }, AccountView];
  "tx.preview": [TxRequest, Preview];
  "tx.send": [TxRequest, Sent];
  "asset.list": [{ account: string }, AssetLists];
  "asset.get": [{ id: string; height?: number }, WalletAsset];
  "asset.history": [{ id: string }, HistoryStep[]];
  "asset.audit": [{ asset_id?: string; file?: string; height?: number; root?: string; out?: string }, AuditResult];
  "doc.verify": [
    { asset_id?: string; package?: string; as: string; height?: number; root?: string; out?: string; files_dir?: string },
    DocVerifyResult,
  ];
  "doc.grant": [{ asset_id?: string; package?: string; as: string; to: string; out?: string }, DocGrantResult];
  "proof.get": [{ account?: string; asset_id?: string; height?: number; out?: string }, ProofInfo];
  "proof.verify": [{ file: string; root?: string }, ProofInfo];
  "book.list": [void, Contact[]];
  "book.put": [{ address: Hex; label: string; verified: boolean; note?: string }, Contact];
  "book.remove": [{ address: Hex }, unknown];
  "activity.list": [{ account?: string; limit?: number }, Activity[]];
  "settings.get": [void, Settings];
  "settings.set": [Settings, Settings];
}

export type Method = keyof Methods;

/** 后台主动发来的通知。 */
export interface Events {
  "chain.head": HeadEvent;
  "tx.progress": ProgressEvent;
  "tx.confirmed": Confirmation;
  "tx.timeout": { txid: Hex; message: string };
  "session.locked": { names: string[]; reason: string };
  "backend.exit": null;
}
