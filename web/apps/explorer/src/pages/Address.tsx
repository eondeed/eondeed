import { ApiError, formatAmount, isHash } from "@eondeed/sdk";
import { HashText, Identicon, Segmented, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useParams, useSearchParams } from "react-router";
import { useApi } from "../api";
import { useM } from "../i18n";
import { Empty, Failed, Section } from "../layout";
import { assetColumns, PagedTable, txColumns } from "../lists";
import { SimulationBadge } from "../simulation";

const TABS = ["txs", "held", "issued"] as const;

export function AddressPage() {
  const { common, address: m } = useM();
  const { addr = "" } = useParams();
  const api = useApi();
  const [params, setParams] = useSearchParams();
  const tab = TABS.find((t) => t === params.get("tab")) ?? "txs";
  const q = useQuery({ queryKey: ["account", addr], queryFn: () => api.account(addr), enabled: isHash(addr) });

  if (!isHash(addr)) {
    return (
      <Section>
        <Empty page title={m.invalid} hint={m.invalidHint} />
      </Section>
    );
  }
  if (q.isError && !(q.error instanceof ApiError && q.error.notFound)) {
    return (
      <Section>
        <Failed page title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />
      </Section>
    );
  }
  const a = q.data;

  return (
    <>
      <Section>
        <div className="flex flex-wrap items-start gap-x-5 gap-y-5 max-sm:[&>svg]:size-11">
          <Identicon value={addr} size={72} />
          <div className="min-w-0 flex-1">
            <h1 className="heading t-1 flex flex-wrap items-center gap-x-4 gap-y-1">
              {m.title}
              <SimulationBadge record={a} account />
              {a?.validator_power ? (
                <span className="rounded-chip bg-line px-2.5 py-1 font-sans text-base leading-normal font-normal tracking-normal text-fg-2">
                  {m.validator(<span className="num text-fg">{a.validator_power}</span>)}
                </span>
              ) : null}
            </h1>
            <HashText value={addr} full className="mt-2 text-fg-2" />
          </div>
          <div className="text-right max-sm:w-full max-sm:text-left">
            <p className="text-fg-2">{m.balance}</p>
            {a ? (
              <p className="num heading t-1">
                {formatAmount(a.balance)} <span className="text-[0.45em] tracking-normal text-fg-2">RWC</span>
              </p>
            ) : (
              <Skeleton className="mt-1 ml-auto h-9 w-40" />
            )}
          </div>
        </div>
        <dl className="mt-9 grid grid-cols-2 gap-x-6 gap-y-5 border-t border-line-strong pt-6 sm:grid-cols-3 lg:grid-cols-5">
          <Item label={m.registration}>
            {a ? (
              a.registered ? (
                <StatusPill tone="ok">{m.registered}</StatusPill>
              ) : (
                <StatusPill tone="off">{m.notRegistered}</StatusPill>
              )
            ) : (
              <Skeleton className="h-5 w-24" />
            )}
          </Item>
          <Item label={m.sent} hint={m.sentHint}>
            {a ? (
              <>
                <span className="num">{common.txCount(a.nonce)}</span>
                {a.pending_nonce > a.nonce && (
                  <span className="num ml-2 text-sm text-warn">{m.inMempool(a.pending_nonce - a.nonce)}</span>
                )}
              </>
            ) : (
              <Skeleton className="h-5 w-16" />
            )}
          </Item>
          <Item label={m.tabs.txs}>{a ? <span className="num">{common.txCount(a.tx_count)}</span> : <Skeleton className="h-5 w-16" />}</Item>
          <Item label={m.tabs.held}>{a ? <span className="num">{common.receiptCount(a.held)}</span> : <Skeleton className="h-5 w-16" />}</Item>
          <Item label={m.tabs.issued}>{a ? <span className="num">{common.receiptCount(a.issued)}</span> : <Skeleton className="h-5 w-16" />}</Item>
        </dl>
        {a?.keys && (
          <p className="mt-7 text-fg-2">
            {m.keys(a.keys.mldsa44, a.keys.slhdsa_sha2_128s, a.keys.mlkem768)}
          </p>
        )}
        {a && !a.registered && (
          <p className="lede mt-7">{m.unregisteredText}</p>
        )}
      </Section>

      <Section tone="band">
        <div className="mb-5 -m-1 overflow-x-auto p-1">
          <Segmented
            label={m.list}
            options={TABS.map((value) => ({ value, label: m.tabs[value] }))}
            value={tab}
            onChange={(v) => setParams(v === "txs" ? {} : { tab: v }, { replace: true })}
          />
        </div>
        {tab === "txs" && (
          <PagedTable
            queryKey={["txs", "addr", addr]}
            fetchPage={(before) => api.txs({ before, limit: 25, addr })}
            columns={(now) => txColumns(now, { self: addr })}
            rowKey={(t) => t.txid}
            caption={m.txsCaption}
            emptyTitle={m.txsEmpty}
            emptyHint={m.txsEmptyHint}
          />
        )}
        {tab === "held" && (
          <PagedTable
            queryKey={["assets", "holder", addr]}
            fetchPage={(before) => api.assets({ before, limit: 25, holder: addr })}
            columns={(now) => assetColumns(now).filter((c) => c.key !== "holder")}
            rowKey={(x) => x.id}
            caption={m.heldCaption}
            emptyTitle={m.heldEmpty}
          />
        )}
        {tab === "issued" && (
          <PagedTable
            queryKey={["assets", "issuer", addr]}
            fetchPage={(before) => api.assets({ before, limit: 25, issuer: addr })}
            columns={(now) => assetColumns(now).filter((c) => c.key !== "issuer")}
            rowKey={(x) => x.id}
            caption={m.issuedCaption}
            emptyTitle={m.issuedEmpty}
          />
        )}
      </Section>
    </>
  );
}

function Item({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div>
      <dt className="text-fg-2" title={hint}>
        {label}
      </dt>
      <dd className="mt-1">{children}</dd>
    </div>
  );
}
