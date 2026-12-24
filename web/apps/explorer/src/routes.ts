// 站内地址。所有链接都从这里取，改路由时只改一处。
export const to = {
  home: () => "/",
  blocks: () => "/blocks",
  block: (ref: number | string) => `/block/${ref}`,
  txs: () => "/txs",
  tx: (id: string) => `/tx/${id}`,
  assets: () => "/assets",
  asset: (id: string) => `/asset/${id}`,
  address: (addr: string) => `/address/${addr}`,
  validators: () => "/validators",
  nodes: () => "/nodes",
  params: () => "/params",
};

export function toSearchHit(kind: string, ref: string): string {
  switch (kind) {
    case "block":
      return to.block(ref);
    case "tx":
      return to.tx(ref);
    case "asset":
      return to.asset(ref);
    default:
      return to.address(ref);
  }
}
