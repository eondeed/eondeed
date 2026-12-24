import { getLang, messages } from "./i18n";
import { API_ERROR_EN, sdkText } from "./text";
import type {
  AccountDetail,
  AssetDetail,
  AssetRow,
  BlockDetail,
  BlockRow,
  ChainParams,
  NodeInfo,
  Page,
  PageParams,
  ProofResult,
  SearchResult,
  StreamHandlers,
  Summary,
  TxDetail,
  TxRow,
  ValidatorList,
} from "./types";

export interface TxQuery extends PageParams {
  type?: string;
  addr?: string;
}

export interface AssetQuery extends PageParams {
  status?: string;
  tier?: string;
  issuer?: string;
  holder?: string;
}

/** 浏览器前端用到的全部数据接口。HTTP 实现和演示用的假实现都满足它。 */
export interface Api {
  summary(): Promise<Summary>;
  blocks(q?: PageParams): Promise<Page<BlockRow>>;
  block(ref: string | number): Promise<BlockDetail>;
  txs(q?: TxQuery): Promise<Page<TxRow>>;
  tx(id: string, raw?: boolean): Promise<TxDetail>;
  account(addr: string): Promise<AccountDetail>;
  accountProof(addr: string, height?: number): Promise<ProofResult>;
  assets(q?: AssetQuery): Promise<Page<AssetRow>>;
  asset(id: string, height?: number): Promise<AssetDetail>;
  assetProof(id: string, height?: number): Promise<ProofResult>;
  validators(): Promise<ValidatorList>;
  nodes(): Promise<{ items: NodeInfo[] }>;
  params(): Promise<ChainParams>;
  search(q: string): Promise<SearchResult>;
  series(limit?: number): Promise<{ items: BlockRow[] }>;
  /** 订阅新区块。返回取消订阅的函数。 */
  subscribe(h: StreamHandlers): () => void;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
  get notFound(): boolean {
    return this.status === 404;
  }
}

/** 把接口错误说成当前语言。切换语言后重新调用就会跟着变，所以不存成文字。 */
export function apiErrorText(e: unknown): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  const m = messages(sdkText).api;
  if (e.code === "offline") return m.offline;
  if (getLang() === "zh") return e.message || (e.notFound ? m.notFound : m.http(e.status));
  return API_ERROR_EN[e.message] ?? API_ERROR_EN[e.code] ?? m.http(e.status);
}

/**
 * 后端转来的节点错误。原文是中文，英文界面把常见的几种换成英文，其余照原文显示。
 */
export function nodeErrorText(raw: string): string {
  if (getLang() === "zh") return raw;
  return raw
    .replace(/^(\S+) 内没有响应$/, "No response within $1")
    .replace(/^无法连接节点 (\S+): /, "Can't reach node $1: ")
    .replace(/^节点返回了无法解析的响应（HTTP (\d+)）$/, "The node sent a response that couldn't be parsed (HTTP $1)")
    .replace(/^结果无法解析: /, "The result couldn't be parsed: ")
    .replace("节点上的链与已有索引接不上", "The chain on the node doesn't match the existing index");
}

function query(params: object): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "" && v !== false) q.set(k, v === true ? "1" : String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : "";
}

/** 连到 rwascan 的 HTTP 实现。base 是站点根，同源部署时留空。 */
export function createHttpApi(base = ""): Api {
  const root = `${base.replace(/\/$/, "")}/api/v1`;

  async function get<T>(path: string, params: object = {}): Promise<T> {
    let resp: Response;
    try {
      resp = await fetch(root + path + query(params), { headers: { Accept: "application/json" } });
    } catch {
      throw new ApiError(0, "offline", "");
    }
    if (!resp.ok) {
      let code = "http_error";
      let message = "";
      try {
        const body = (await resp.json()) as { error?: { code?: string; message?: string } };
        if (body.error?.code) code = body.error.code;
        if (body.error?.message) message = body.error.message;
      } catch {
        // 响应不是 JSON 时只报状态码。
      }
      throw new ApiError(resp.status, code, message);
    }
    return (await resp.json()) as T;
  }

  return {
    summary: () => get("/summary"),
    blocks: (q) => get("/blocks", q),
    block: (ref) => get(`/blocks/${ref}`),
    txs: (q) => get("/txs", q),
    tx: (id, raw) => get(`/txs/${id}`, { raw }),
    account: (addr) => get(`/accounts/${addr}`),
    accountProof: (addr, height) => get(`/accounts/${addr}/proof`, { height }),
    assets: (q) => get("/assets", q),
    asset: (id, height) => get(`/assets/${id}`, { height }),
    assetProof: (id, height) => get(`/assets/${id}/proof`, { height }),
    validators: () => get("/validators"),
    nodes: () => get("/nodes"),
    params: () => get("/params"),
    search: (q) => get("/search", { q }),
    series: (limit) => get("/stats/series", { limit }),

    subscribe(h) {
      const es = new EventSource(`${root}/stream`);
      // 第一次 hello 只说明连上了；断线重连后再收到的 hello 意味着中间可能漏了
      // 区块，按重置处理，让页面重新取数据。
      let seen = false;
      es.addEventListener("hello", () => {
        h.onStatus?.(true);
        if (seen) h.onReset?.();
        seen = true;
      });
      es.addEventListener("block", (e) => h.onBlock?.(JSON.parse((e as MessageEvent<string>).data)));
      es.addEventListener("reset", () => h.onReset?.());
      es.onerror = () => h.onStatus?.(false);
      return () => es.close();
    },
  };
}
