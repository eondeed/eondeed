import { ApiError, formatAmount, formatInt, isHash } from "@eondeed/sdk";
import { EmptyState, ErrorState, HashText, Identicon, Panel, Segmented, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useParams, useSearchParams } from "react-router";
import { useApi } from "../api";
import { assetColumns, PagedTable, txColumns } from "../lists";

const TABS = [
  { value: "txs", label: "相关交易" },
  { value: "held", label: "持有的仓单" },
  { value: "issued", label: "签发的仓单" },
] as const;

type Tab = (typeof TABS)[number]["value"];

export function AddressPage() {
  const { addr = "" } = useParams();
  const api = useApi();
  const [params, setParams] = useSearchParams();
  const tab = (TABS.find((t) => t.value === params.get("tab"))?.value ?? "txs") as Tab;
  const q = useQuery({ queryKey: ["account", addr], queryFn: () => api.account(addr), enabled: isHash(addr) });

  if (!isHash(addr)) {
    return (
      <Panel>
        <EmptyState title="这不是一个地址" hint="地址是 96 位十六进制，由账户三把公钥的哈希得到。" />
      </Panel>
    );
  }
  if (q.isError && !(q.error instanceof ApiError && q.error.notFound)) {
    return (
      <Panel>
        <ErrorState title="地址没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
      </Panel>
    );
  }
  const a = q.data;

  return (
    <div className="grid gap-5">
      <section className="rounded-panel border border-line bg-surface p-6 shadow-panel">
        <div className="flex flex-wrap items-start gap-x-5 gap-y-4">
          <Identicon value={addr} size={52} />
          <div className="min-w-0 flex-1">
            <h1 className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[1.35rem] leading-tight font-semibold tracking-tight">
              地址
              {a?.validator_power ? (
                <span className="rounded-chip bg-line px-2 py-0.5 text-sm font-normal text-fg-2">
                  验证者，投票权 <span className="num text-fg">{a.validator_power}</span>
                </span>
              ) : null}
            </h1>
            <HashText value={addr} full className="mt-1.5 text-fg-2" />
          </div>
          <div className="text-right max-sm:w-full max-sm:text-left">
            <p className="text-sm text-fg-2">余额</p>
            {a ? (
              <p className="num text-[1.9rem] leading-tight font-semibold tracking-tight">
                {formatAmount(a.balance)} <span className="text-base font-normal text-fg-2">RWC</span>
              </p>
            ) : (
              <Skeleton className="mt-1 ml-auto h-9 w-40" />
            )}
          </div>
        </div>
        <dl className="mt-6 grid grid-cols-2 gap-x-6 gap-y-4 border-t border-line pt-5 sm:grid-cols-3 lg:grid-cols-5">
          <Item label="登记状态">
            {a ? (
              a.registered ? (
                <StatusPill tone="ok">已登记公钥</StatusPill>
              ) : (
                <StatusPill tone="off">还没有登记公钥</StatusPill>
              )
            ) : (
              <Skeleton className="h-5 w-24" />
            )}
          </Item>
          <Item label="已发出交易" hint="账户的 Nonce">
            {a ? (
              <>
                <span className="num">{formatInt(a.nonce)} 笔</span>
                {a.pending_nonce > a.nonce && (
                  <span className="num ml-2 text-sm text-warn">另有 {a.pending_nonce - a.nonce} 笔在交易池</span>
                )}
              </>
            ) : (
              <Skeleton className="h-5 w-16" />
            )}
          </Item>
          <Item label="相关交易">{a ? <span className="num">{formatInt(a.tx_count)} 笔</span> : <Skeleton className="h-5 w-16" />}</Item>
          <Item label="持有的仓单">{a ? <span className="num">{formatInt(a.held)} 张</span> : <Skeleton className="h-5 w-16" />}</Item>
          <Item label="签发的仓单">{a ? <span className="num">{formatInt(a.issued)} 张</span> : <Skeleton className="h-5 w-16" />}</Item>
        </dl>
        {a?.keys && (
          <p className="mt-5 text-sm text-fg-2">
            登记了三把公钥：ML-DSA-44 <span className="num text-fg">{formatInt(a.keys.mldsa44)}</span> 字节，
            SLH-DSA-SHA2-128s <span className="num text-fg">{formatInt(a.keys.slhdsa_sha2_128s)}</span> 字节，
            ML-KEM-768 <span className="num text-fg">{formatInt(a.keys.mlkem768)}</span> 字节（用来给它加密资料密钥）。
          </p>
        )}
        {a && !a.registered && (
          <p className="mt-5 max-w-[70ch] text-sm text-fg-2">
            这个地址能收款，也能被指定为仓单的持有人。要发交易，得先发一笔登记交易把公钥写到链上。
          </p>
        )}
      </section>

      <Panel
        title={
          <Segmented
            label="列表内容"
            options={TABS}
            value={tab}
            onChange={(v) => setParams(v === "txs" ? {} : { tab: v }, { replace: true })}
          />
        }
        flush
      >
        {tab === "txs" && (
          <PagedTable
            queryKey={["txs", "addr", addr]}
            fetchPage={(before) => api.txs({ before, limit: 25, addr })}
            columns={(now) => txColumns(now, { self: addr })}
            rowKey={(t) => t.txid}
            caption="这个地址的相关交易"
            emptyTitle="这个地址还没有交易"
            emptyHint="它发出的交易，以及付给它、把仓单交给它的交易，都会列在这里。"
          />
        )}
        {tab === "held" && (
          <PagedTable
            queryKey={["assets", "holder", addr]}
            fetchPage={(before) => api.assets({ before, limit: 25, holder: addr })}
            columns={(now) => assetColumns(now).filter((c) => c.key !== "holder")}
            rowKey={(x) => x.id}
            caption="这个地址持有的仓单"
            emptyTitle="这个地址没有持有仓单"
          />
        )}
        {tab === "issued" && (
          <PagedTable
            queryKey={["assets", "issuer", addr]}
            fetchPage={(before) => api.assets({ before, limit: 25, issuer: addr })}
            columns={(now) => assetColumns(now).filter((c) => c.key !== "issuer")}
            rowKey={(x) => x.id}
            caption="这个地址签发的仓单"
            emptyTitle="这个地址没有签发过仓单"
          />
        )}
      </Panel>
    </div>
  );
}

function Item({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div>
      <dt className="text-sm text-fg-2" title={hint}>
        {label}
      </dt>
      <dd className="mt-1">{children}</dd>
    </div>
  );
}
