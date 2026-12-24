// 浏览器后端 rwascan 的接口类型，与 internal/scan 和 internal/rpc 的 JSON 一一对应。

/** 96 位十六进制：地址、交易 ID、区块 ID、资产 ID 都是 48 字节。 */
export type Hex = string;

/** 金额：最小单位的十进制字符串。1 RWC = 1,000,000 最小单位。 */
export type Amount = string;

export type TxType = "REGISTER" | "PAY" | "ISSUE" | "TRANSFER" | "REDEEM";
export type Tier = "single" | "dual";
export type AssetStatus = "active" | "redeemed";

export interface Params {
  base_fee: number;
  register_fee: number;
  block_reward: number;
  max_block_bytes: number;
  max_tx_bytes: number;
  block_interval_ms: number;
  /** 触发双签的最小存证天数。0 表示任何仓单都不要求双签。 */
  dual_sig_min_days: number;
}

export interface Validator {
  operator: Hex;
  consensus_pubkey: Hex;
  power: number;
}

export interface ChainParams {
  chain_id: string;
  genesis_hash: Hex;
  params: Params;
  validators: Validator[];
}

export interface Totals {
  txs: number;
  tx_bytes: number;
  by_type: Partial<Record<TxType, number>>;
  bytes_by_type: Partial<Record<TxType, number>>;
  single_txs: number;
  dual_txs: number;
  single_bytes: number;
  dual_bytes: number;
  sig_bytes: Record<string, number>;
  fees: Amount;
  assets: number;
  assets_active: number;
  assets_redeemed: number;
  assets_single: number;
  assets_dual: number;
  addresses: number;
}

export interface Summary {
  chain_id: string;
  genesis_hash: Hex;
  /** 每次索引被清空加一：链被重置过。 */
  epoch: number;
  /** 节点的链头高度。 */
  height: number;
  /** 索引到的高度。 */
  indexed: number;
  sync_error?: string;
  block_id: Hex;
  state_root: Hex;
  time_ms: number;
  mempool_txs: number;
  mempool_bytes: number;
  validators: number;
  peers: number;
  avg_interval_ms: number;
  tps: number;
  params: Params;
  totals: Totals;
}

export interface BlockRow {
  height: number;
  id: Hex;
  time_ms: number;
  proposer: Hex;
  tx_count: number;
  tx_bytes: number;
  block_bytes: number;
  last_commit_bytes: number;
  interval_ms: number;
  round: number;
  signers: number;
  power: number;
  total_power: number;
  single_txs: number;
  dual_txs: number;
  sig_bytes: Record<string, number>;
}

export interface TxRow {
  seq: number;
  txid: Hex;
  type: TxType;
  sender: Hex;
  nonce: number;
  fee: Amount;
  size: number;
  sig_algs: string[];
  height: number;
  index: number;
  time_ms: number;
  /** PAY 的收款方、ISSUE 的持有人、TRANSFER 的受让人。 */
  to?: Hex;
  amount?: Amount;
  asset_id?: Hex;
}

export interface Header {
  version: number;
  chain_id: string;
  height: number;
  time_ms: number;
  prev_hash: Hex;
  tx_root: Hex;
  state_root: Hex;
  validators_hash: Hex;
  next_validators_hash: Hex;
  last_commit_hash: Hex;
  proposer: Hex;
}

export interface BlockCommit {
  round: number;
  signers: Hex[];
  power: number;
  total_power: number;
}

export interface BlockDetail {
  id: Hex;
  header: Header;
  tx_count: number;
  tx_bytes: number;
  block_bytes: number;
  last_commit_bytes: number;
  txids: Hex[];
  commit?: BlockCommit;
  indexed: boolean;
  interval_ms: number;
  single_txs: number;
  dual_txs: number;
  sig_bytes: Record<string, number>;
  txs: TxRow[];
}

export interface AccountKeysHex {
  mldsa44: Hex;
  slhdsa_sha2_128s: Hex;
  mlkem768: Hex;
}

export interface PayPayload {
  to: Hex;
  amount: Amount;
}
export interface IssuePayload {
  asset_id: Hex;
  holder: Hex;
  commitment: Hex;
  retention_days: number;
  tier: Tier;
}
export interface TransferPayload {
  asset_id: Hex;
  to: Hex;
  expected_version: number;
}
export interface RedeemPayload {
  asset_id: Hex;
  expected_version: number;
}

interface TxDetailBase {
  txid: Hex;
  wid: Hex;
  status: "pending" | "confirmed";
  sender: Hex;
  nonce: number;
  fee: Amount;
  size: number;
  sig_algs: string[];
  /** 以下几项只在已确认时有值。 */
  height?: number;
  index: number;
  block_id?: Hex;
  block_tx_count?: number;
  inclusion_proof?: Hex[];
  raw?: Hex;
  /** 所在区块的时间；没确认或索引还没同步到时为 0。 */
  time_ms: number;
}

export type TxDetail = TxDetailBase &
  (
    | { type: "REGISTER"; payload: AccountKeysHex }
    | { type: "PAY"; payload: PayPayload }
    | { type: "ISSUE"; payload: IssuePayload }
    | { type: "TRANSFER"; payload: TransferPayload }
    | { type: "REDEEM"; payload: RedeemPayload }
  );

export interface AccountDetail {
  address: Hex;
  height: number;
  nonce: number;
  pending_nonce: number;
  balance: Amount;
  registered: boolean;
  /** 三把公钥的字节数；未登记时为 null。 */
  keys: { mldsa44: number; slhdsa_sha2_128s: number; mlkem768: number } | null;
  tx_count: number;
  held: number;
  issued: number;
  validator_power?: number;
}

export interface AssetStep {
  /** 这一步之后的资产版本号，0 是签发。 */
  version: number;
  txid: Hex;
  type: "ISSUE" | "TRANSFER" | "REDEEM";
  from: Hex;
  /** 这一步之后的持有人；核销没有。 */
  to?: Hex;
  sig_algs: string[];
  size: number;
  fee: Amount;
  height: number;
  time_ms: number;
}

export interface AssetRow {
  seq: number;
  id: Hex;
  issuer: Hex;
  holder: Hex;
  commitment: Hex;
  retention_days: number;
  tier: Tier;
  required_sigs: string[];
  status: AssetStatus;
  version: number;
  issued_height: number;
  issued_time_ms: number;
  updated_height: number;
  updated_time_ms: number;
}

export interface AssetDetail {
  id: Hex;
  /** 读取这份记录时的高度。 */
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
  indexed: boolean;
  issued_height: number;
  issued_time_ms: number;
  updated_height: number;
  updated_time_ms: number;
  steps: AssetStep[];
}

export interface StateProof {
  address?: Hex;
  asset_id?: Hex;
  height: number;
  state_root: Hex;
  value: Hex;
  proof: unknown;
}

export interface ProofResult {
  proof: StateProof;
  /** 记录在这个高度是否存在。 */
  exists: boolean;
  /** 后端已验证证明能把记录连到状态根。 */
  verified: boolean;
}

export interface ValidatorRow {
  operator: Hex;
  consensus_key_bytes: number;
  power: number;
  proposed: number;
  signed: number;
}

export interface ValidatorList {
  items: ValidatorRow[];
  total_power: number;
  /** 已索引的区块数，签名参与率的分母。 */
  blocks: number;
}

export interface NodeStatus {
  chain_id: string;
  genesis_hash: Hex;
  height: number;
  block_id: Hex;
  state_root: Hex;
  time_ms: number;
  mempool_txs: number;
  mempool_bytes: number;
  validators: number;
  peers: number;
}

export type ConsensusStep = "propose" | "prevote" | "precommit" | "commit" | string;

export interface ConsensusState {
  height: number;
  round: number;
  step: ConsensusStep;
  proposer: Hex;
  locked_round: number;
  locked_block: Hex;
  valid_round: number;
  valid_block: Hex;
  prevote_power: number;
  precommit_power: number;
  total_power: number;
  /** 本节点的验证者地址；只跟随不投票的节点为 null。 */
  validator: Hex | null;
}

export interface Peer {
  id: string;
  addr?: string;
  connected: boolean;
  height: number;
}

export interface NetInfo {
  node_id: string;
  listen: string[];
  peers: Peer[];
}

export interface NodeMetrics {
  uptime_ms: number;
  cpu_user_ms: number;
  cpu_sys_ms: number;
  cpus: number;
  disk_bytes: number;
  p2p_in_bytes: number;
  p2p_out_bytes: number;
  protocols: { protocol: string; in_bytes: number; out_bytes: number }[] | null;
  sig_verify: { alg: string; count: number; total_us: number }[] | null;
  sigcache_size: number;
  sync_writes: number;
  sync_ms: number;
  sync_max_ms: number;
  db_stalls: number;
  db_stall_ms: number;
}

export interface NodeInfo {
  name: string;
  url: string;
  ok: boolean;
  error?: string;
  latency_ms: number;
  status: NodeStatus | null;
  consensus: ConsensusState | null;
  net: NetInfo | null;
  metrics: NodeMetrics | null;
}

export interface SearchMatch {
  kind: "block" | "tx" | "asset" | "address";
  ref: string;
}

export interface SearchResult {
  /** 为空表示没有唯一的结果，这时看 matches。 */
  kind: SearchMatch["kind"] | "";
  ref: string;
  matches: SearchMatch[];
}

export interface Page<T> {
  items: T[];
  /** 取下一页时作为 before 传回；没有更早的数据时不出现。 */
  next_before?: number;
  total?: number;
}

export interface PageParams {
  before?: number;
  limit?: number;
}

export interface StreamHandlers {
  /** 索引到一个新区块。 */
  onBlock?: (b: BlockRow) => void;
  /** 链被重置，之前取到的数据全部作废。 */
  onReset?: () => void;
  /** 连接状态变化。 */
  onStatus?: (connected: boolean) => void;
}
