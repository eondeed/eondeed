import { apiErrorText, formatBytes, formatDuration, formatInt, nodeErrorText, retentionLabel, sigAlg, type Summary } from "@eondeed/sdk";
import {
  BlockRibbon,
  ConsensusSteps,
  DataTable,
  EmptyState,
  ErrorState,
  Panel,
  SizeLegend,
  Skeleton,
  TierBadge,
} from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Info } from "lucide-react";
import { Link } from "react-router";
import { useApi, useNow } from "../api";
import { useM } from "../i18n";
import { blockColumns, txColumns } from "../lists";
import { to } from "../routes";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

export function HomePage() {
  const { common, home: m, blocks: mb, txs: mt, simulation } = useM();
  const api = useApi();
  const now = useNow();
  const summary = useQuery({ queryKey: ["summary"], queryFn: () => api.summary() });
  const series = useQuery({ queryKey: ["series", 84], queryFn: () => api.series(84) });
  const blocks = useQuery({ queryKey: ["blocks", "home"], queryFn: () => api.blocks({ limit: 7 }) });
  const txs = useQuery({ queryKey: ["txs", "home"], queryFn: () => api.txs({ limit: 7 }) });
  // 共识状态变得比出块快，单独每秒取一次。
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => api.nodes(), refetchInterval: 1000, staleTime: 0 });

  if (summary.isError) {
    return (
      <Panel>
        <ErrorState title={m.backendDown} detail={apiErrorText(summary.error)} onRetry={() => void summary.refetch()} />
      </Panel>
    );
  }
  const s = summary.data;
  const consensus = nodes.data?.items.find((n) => n.consensus)?.consensus;

  return (
    <div className="grid gap-5">
      <section className="grid items-end gap-x-10 gap-y-6 rounded-panel border border-line bg-surface p-6 shadow-panel lg:grid-cols-[auto_1fr]">
        <div>
          <p className="text-fg-2">{m.head(s ? s.chain_id : <Skeleton className="inline-block h-4 w-24 align-middle" />)}</p>
          <p className="num mt-1 w-fit text-[4.25rem] leading-none font-semibold tracking-tight">
            {s ? formatInt(s.height) : "—"}
          </p>
          <p className="mt-3 text-fg-2">
            {s ? (
              m.pace(s.avg_interval_ms > 0 ? formatDuration(s.avg_interval_ms) : "—", s.validators)
            ) : (
              <Skeleton className="h-5 w-56" />
            )}
          </p>
          {s && s.indexed < s.height && (
            <p className="mt-1 text-sm text-warn">{m.behind(s.height - s.indexed)}</p>
          )}
          {s?.sync_error && <p className="mt-1 text-sm text-bad">{m.nodeDown(nodeErrorText(s.sync_error))}</p>}
        </div>
        <div className="min-w-0">
          <div className="mb-2 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
            <h2 className="text-sm text-fg-2">{m.ribbon}</h2>
            <SizeLegend />
          </div>
          {series.data ? (
            <BlockRibbon blocks={series.data.items} hrefOf={to.block} />
          ) : (
            <Skeleton className="h-[132px] w-full" />
          )}
        </div>
      </section>

      <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-panel border border-line bg-line lg:grid-cols-4">
        <Stat label={m.mempool} value={s && common.txCount(s.mempool_txs)} note={s && formatBytes(s.mempool_bytes)} />
        <Stat label={m.tps} value={s && m.tpsValue(s.tps.toFixed(s.tps < 10 ? 2 : 1))} note={m.tpsNote} />
        <Stat label={m.totalTxs} value={s && common.txCount(s.totals.txs)} note={s && formatBytes(s.totals.tx_bytes)} />
        <Stat
          label={m.assets}
          value={s && m.active(s.totals.assets_active)}
          note={s && m.redeemed(s.totals.assets_redeemed)}
        />
      </dl>
      <p role="note" className="-mt-3 flex items-start gap-1.5 text-sm text-fg-2">
        <Info aria-hidden size={15} className="mt-0.5 shrink-0" />
        {simulation.totals}
      </p>

      <div className="grid gap-5 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        <Panel title={m.consensus}>
          {consensus ? (
            <ConsensusSteps state={consensus} />
          ) : nodes.isPending ? (
            <Skeleton className="h-32 w-full" />
          ) : (
            <p className="text-sm text-fg-2">{m.noConsensus}</p>
          )}
        </Panel>
        <Panel title={m.policy} aside={<Link to={to.params()} className="link">{m.params}</Link>}>
          {s ? <SigPolicy s={s} /> : <Skeleton className="h-32 w-full" />}
        </Panel>
      </div>

      <div className="grid gap-5 xl:grid-cols-2">
        <Panel title={m.latestBlocks} aside={<Link to={to.blocks()} className="link">{m.allBlocks}</Link>} flush>
          <DataTable
            caption={m.latestBlocks}
            columns={blockColumns(now).filter((c) => c.key !== "proposer")}
            rows={blocks.data?.items}
            rowKey={(b) => b.height}
            empty={<EmptyState title={mb.empty} hint={mb.emptyHint} />}
          />
        </Panel>
        <Panel title={m.latestTxs} aside={<Link to={to.txs()} className="link">{m.allTxs}</Link>} flush>
          <DataTable
            caption={m.latestTxs}
            columns={txColumns(now).filter((c) => c.key !== "parties" && c.key !== "what")}
            rows={txs.data?.items}
            rowKey={(t) => t.txid}
            empty={<EmptyState title={mt.empty} hint={mt.emptyHint} />}
          />
        </Panel>
      </div>
    </div>
  );
}

function Stat({ label, value, note }: { label: string; value?: string; note?: string }) {
  return (
    <div className="bg-surface px-5 py-4">
      <dt className="text-sm text-fg-2">{label}</dt>
      <dd className="mt-1">
        {value ? <span className="num text-xl font-medium">{value}</span> : <Skeleton className="h-7 w-24" />}
        {note && <span className="num mt-0.5 block text-sm text-fg-3">{note}</span>}
      </dd>
    </div>
  );
}

/** 签名策略：单签和双签各有多少笔、平均多大，以及全部交易字节的去向。 */
function SigPolicy({ s }: { s: Summary }) {
  const { common, home: m } = useM();
  const t = s.totals;
  const ml = t.sig_bytes[ML] ?? 0;
  const slh = t.sig_bytes[SLH] ?? 0;
  const body = Math.max(0, t.tx_bytes - ml - slh);
  const pct = (n: number) => (t.tx_bytes > 0 ? `${((n / t.tx_bytes) * 100).toFixed(1)}%` : "—");
  const avg = (bytes: number, n: number) => (n > 0 ? formatBytes(Math.round(bytes / n)) : "—");
  const days = s.params.dual_sig_min_days;
  return (
    <div>
      <p className="text-sm text-fg-2">
        {days === 0
          ? m.policyOff
          : days === 1
            ? m.policyAll
            : m.policyFrom(days, retentionLabel(days))}
      </p>
      <dl className="mt-4 grid grid-cols-2 gap-4">
        {(
          [
            ["single", t.single_txs, t.single_bytes],
            ["dual", t.dual_txs, t.dual_bytes],
          ] as const
        ).map(([tier, n, bytes]) => (
          <div key={tier}>
            <dt>
              <TierBadge tier={tier} />
            </dt>
            <dd className="mt-1.5">
              <span className="num text-xl font-medium">{common.txCount(n)}</span>
              <span className="num block text-sm text-fg-2">{m.avg(avg(bytes, n))}</span>
            </dd>
          </div>
        ))}
      </dl>
      <div className="mt-5">
        <p className="mb-1.5 text-sm text-fg-2">{m.bytesGo}</p>
        <div
          role="img"
          aria-label={m.bytesLabel(pct(body), pct(ml), pct(slh))}
          className="flex h-3 gap-px overflow-hidden rounded-full bg-line"
        >
          <span className="bg-body-bytes" style={{ flexGrow: body }} />
          <span className="bg-mldsa" style={{ flexGrow: ml }} />
          <span className="bg-slhdsa" style={{ flexGrow: slh }} />
        </div>
        <ul className="mt-2 grid grid-cols-3 gap-2 text-sm">
          {(
            [
              [m.body, body, "bg-body-bytes"],
              [m.sigOf(sigAlg(ML).short), ml, "bg-mldsa"],
              [m.sigOf(sigAlg(SLH).short), slh, "bg-slhdsa"],
            ] as const
          ).map(([label, n, fill]) => (
            <li key={label}>
              <span className="flex items-center gap-1.5 text-fg-2">
                <span aria-hidden className={`size-2 shrink-0 rounded-[2px] ${fill}`} />
                <span className="truncate">{label}</span>
              </span>
              <span className="num">{pct(n)}</span>
              <span className="num ml-1.5 text-fg-3">{formatBytes(n)}</span>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
