import { formatBytes, formatDuration, formatInt, nodeErrorText, retentionLabel, sigAlg, timeAgo, type BlockRow, type Summary } from "@eondeed/sdk";
import { BlockRibbon, cx, DataTable, SizeLegend, Skeleton, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight } from "lucide-react";
import type { CSSProperties } from "react";
import { Link } from "react-router";
import { useApi, useNow } from "../api";
import { useM } from "../i18n";
import { BytesBar, Empty, Failed, Section, Stat } from "../layout";
import { txColumns } from "../lists";
import { NextBlock } from "../next-block";
import { to } from "../routes";
import { LiveStatus } from "../shell";
import { SearchBox } from "../search";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";
/** 宽屏放 6 个，窄一些的屏幕少放几个（index.css 的 .chain）。 */
const CHAIN = 6;

export function HomePage() {
  const { shell, home: m, txs: mt, list, nodes: nodeText, validators: validatorText } = useM();
  const api = useApi();
  const now = useNow();
  const summary = useQuery({ queryKey: ["summary"], queryFn: () => api.summary() });
  const series = useQuery({ queryKey: ["series", 84], queryFn: () => api.series(84) });
  const txs = useQuery({ queryKey: ["txs", "home"], queryFn: () => api.txs({ limit: 8 }) });
  const validators = useQuery({ queryKey: ["validators"], queryFn: () => api.validators() });
  // 共识状态变得比出块快，单独每秒取一次。
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => api.nodes(), refetchInterval: 1000, staleTime: 0 });

  const search = (
    <div className="hero-search">
      <h1 className="heading">{shell.explorer}</h1>
      <SearchBox large />
    </div>
  );

  if (summary.isError) {
    return (
      <Section>
        {search}
        <Failed title={m.backendDown} error={summary.error} onRetry={() => void summary.refetch()} />
      </Section>
    );
  }
  const s = summary.data;
  const consensus = nodes.data?.items.find((n) => n.consensus)?.consensus;
  const blocks = series.isError ? undefined : series.data?.items;
  // 没有交易时柱子都是一条线，不留一大片空白，也不放用不上的图例。
  const quiet = blocks?.every((b) => b.tx_count === 0);

  return (
    <>
      <div className="hero">
        {search}
        <div className="hero-top">
          <Head s={s} blocks={blocks} />
          {nodes.isError ? (
            <Failed title={nodeText.loadError} error={nodes.error} onRetry={() => void nodes.refetch()} />
          ) : validators.isError ? (
            <Failed title={validatorText.loadError} error={validators.error} onRetry={() => void validators.refetch()} />
          ) : s && consensus && validators.data ? (
            <NextBlock state={consensus} summary={s} validators={validators.data.items} blocks={blocks ?? []} />
          ) : !s || nodes.isPending || validators.isPending ? (
            <Skeleton className="min-h-44 w-full" />
          ) : (
            <p className="self-center text-fg-2">{m.noConsensus}</p>
          )}
        </div>
        <Numbers s={s} />
        {series.isError ? (
          <Failed title={list.loadError} error={series.error} onRetry={() => void series.refetch()} />
        ) : (
          <LatestBlocks blocks={blocks} />
        )}
      </div>

      {!series.isError && (
        <Section tone="band" title={m.ribbon} aside={!quiet && <SizeLegend />}>
          <p className="-mt-4 mb-6 text-fg-2">{quiet ? m.ribbonEmpty(blocks?.length ?? 0) : m.ribbonNote}</p>
          {blocks ? (
            <BlockRibbon blocks={blocks} hrefOf={to.block} height={quiet ? 12 : 150} className="ribbon" />
          ) : (
            <Skeleton className="h-[150px] w-full" />
          )}
        </Section>
      )}

      {s ? (
        <SigPolicy s={s} />
      ) : (
        <Section title={m.policy}>
          <Skeleton className="h-40 w-full" />
        </Section>
      )}

      <Section
        tone="band"
        title={m.latestTxs}
        aside={
          <Link to={to.txs()} className="link inline-flex items-center gap-2">
            {m.allTxs} <ArrowUpRight aria-hidden size={17} />
          </Link>
        }
      >
        {txs.isError ? (
          <Failed title={list.loadError} error={txs.error} onRetry={() => void txs.refetch()} />
        ) : (
          <DataTable
            caption={m.latestTxs}
            columns={txColumns(now)}
            rows={txs.data?.items}
            rowKey={(t) => t.txid}
            empty={<Empty title={mt.empty} hint={mt.emptyHint} />}
          />
        )}
      </Section>
    </>
  );
}

/** 首屏左上：当前高度。 */
function Head({ s, blocks }: { s?: Summary; blocks?: BlockRow[] }) {
  const m = useM().home;
  const height = s ? formatInt(s.height) : "—";
  return (
    <div className="head-block">
      <p className="flex flex-wrap items-center gap-x-4 gap-y-1 text-fg-2">
        <span>{m.head(s ? s.chain_id : <Skeleton className="inline-block h-4 w-24 align-middle" />)}</span>
        <LiveStatus />
      </p>
      <div className="head-history">
        <p className="num heading hero-height" style={{ "--digits": Math.max(height.length, 3) } as CSSProperties}>
          {s && s.height > 0 ? <Link to={to.block(s.height)} title={m.latestBlocks}>{height}</Link> : height}
        </p>
        {blocks && blocks.length > 0 && (
          <div className="head-chart" role="group" aria-label={m.ribbon} title={m.ribbonNote}>
            <BlockRibbon blocks={blocks.slice(-16)} hrefOf={to.block} height={68} />
          </div>
        )}
      </div>
      {s ? (
        <p className="text-fg-2">{m.pace(s.avg_interval_ms > 0 ? formatDuration(s.avg_interval_ms) : "—", s.validators)}</p>
      ) : (
        <Skeleton className="h-6 w-56" />
      )}
      {s && s.indexed < s.height && <p className="mt-1 text-warn">{m.behind(s.height - s.indexed)}</p>}
      {s?.sync_error && <p className="mt-1 text-bad">{m.nodeDown(nodeErrorText(s.sync_error))}</p>}
    </div>
  );
}

/** 搜索框下面的一行数字。 */
function Numbers({ s }: { s?: Summary }) {
  const { common, home: m, simulation } = useM();
  return (
    <div>
      <dl className="stats">
        <Stat label={m.mempool} value={s && common.txCount(s.mempool_txs)} note={s && formatBytes(s.mempool_bytes)} />
        <Stat label={m.tps} value={s && m.tpsValue(s.tps.toFixed(s.tps < 10 ? 2 : 1))} note={m.tpsNote} />
        <Stat label={m.totalTxs} value={s && common.txCount(s.totals.txs)} note={s && formatBytes(s.totals.tx_bytes)} />
        <Stat label={m.assets} value={s && m.active(s.totals.assets_active)} note={s && m.redeemed(s.totals.assets_redeemed)} />
      </dl>
      <p role="note" className="mt-3 text-sm text-fg-2">{simulation.totals}</p>
    </div>
  );
}

/** 首屏底边：最新的几个区块，新的在前，用线连着。和官网首页是同一种画法。 */
function LatestBlocks({ blocks }: { blocks?: BlockRow[] }) {
  const { home: m, blocks: mb } = useM();
  const now = useNow();
  const rows = blocks?.slice(-CHAIN).reverse();
  return (
    <section aria-label={m.latestBlocks}>
      <div className="mb-4 flex items-baseline justify-between gap-6">
        <h2 className="heading t-2">{m.latestBlocks}</h2>
        <Link to={to.blocks()} className="link inline-flex items-center gap-2 text-fg-2">
          {m.allBlocks}<ArrowUpRight aria-hidden size={17} />
        </Link>
      </div>
      {rows?.length === 0 ? (
        <p className="chain-block block text-fg-2">
          <span className="font-semibold text-fg">{mb.empty}</span> {mb.emptyHint}
        </p>
      ) : (
        <ol className="chain" aria-busy={!rows}>
          {rows
            ? rows.map((b, i) => {
                const txs = b.tx_count === 0 ? m.noTxs : m.blockTxs(b.tx_count);
                return (
                  <li key={b.height} className={cx(i === 0 && "animate-block-in")}>
                    <Link to={to.block(b.height)} aria-label={m.blockLabel(formatInt(b.height), txs)} className="chain-block">
                      <span className="num chain-height">{formatInt(b.height)}</span>
                      <span className="num text-fg-2">{timeAgo(b.time_ms, now)}</span>
                      <span className={cx("num", b.tx_count === 0 && "text-fg-2")}>{txs}</span>
                      <span className="num chain-size text-fg-2">{formatBytes(b.block_bytes)}</span>
                      <ChainBytes b={b} />
                    </Link>
                  </li>
                );
              })
            : Array.from({ length: CHAIN }, (_, i) => (
                <li key={i}>
                  <span className="chain-block" />
                </li>
              ))}
        </ol>
      )}
    </section>
  );
}

/** 区块底边的一条：里面的交易由哪些字节组成。空块只有底色。 */
function ChainBytes({ b }: { b: BlockRow }) {
  const ml = b.sig_bytes[ML] ?? 0;
  const slh = b.sig_bytes[SLH] ?? 0;
  return (
    <span aria-hidden className="chain-bytes">
      {b.tx_count > 0 && (
        <>
          <span className="bg-body-bytes" style={{ flexGrow: Math.max(0, b.tx_bytes - ml - slh) }} />
          <span className="bg-mldsa" style={{ flexGrow: ml }} />
          <span className="bg-slhdsa" style={{ flexGrow: slh }} />
        </>
      )}
    </span>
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
  const note = (n: number) => (
    <>
      {pct(n)} <span className="ml-1 font-normal text-fg-2">{formatBytes(n)}</span>
    </>
  );
  return (
    <Section title={m.policy} aside={<Link to={to.params()} className="link">{m.params}</Link>} flush>
      <div className="split">
        <p className="lede">{days === 0 ? m.policyOff : days === 1 ? m.policyAll : m.policyFrom(days, retentionLabel(days))}</p>
        <dl className="grid grid-cols-2 gap-6 lg:justify-self-end lg:gap-16">
          {(
            [
              ["single", t.single_txs, t.single_bytes],
              ["dual", t.dual_txs, t.dual_bytes],
            ] as const
          ).map(([tier, n, bytes]) => (
            <Stat key={tier} label={<TierBadge tier={tier} />} value={common.txCount(n)} note={m.avg(avg(bytes, n))} />
          ))}
        </dl>
      </div>
      <h3 className="mt-10 font-semibold">{m.bytesGo}</h3>
      <BytesBar
        label={m.bytesLabel(pct(body), pct(ml), pct(slh))}
        parts={[
          { label: m.body, bytes: body, note: note(body) },
          { alg: ML, label: m.sigOf(sigAlg(ML).short), bytes: ml, note: note(ml) },
          { alg: SLH, label: m.sigOf(sigAlg(SLH).short), bytes: slh, note: note(slh) },
        ]}
      />
    </Section>
  );
}
