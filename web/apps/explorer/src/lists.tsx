import {
  formatAmount,
  formatBytes,
  formatInt,
  retentionLabel,
  statusLabel,
  timeAgo,
  type AssetRow,
  type BlockRow,
  type Page,
  type TxRow,
} from "@eondeed/sdk";
import {
  AddressTag,
  DataTable,
  HashText,
  LoadMore,
  SizeBar,
  StatusPill,
  TierBadge,
  TxTypeTag,
  type Column,
} from "@eondeed/ui";
import { useInfiniteQuery, type QueryKey } from "@tanstack/react-query";
import { ArrowRight } from "lucide-react";
import { Link } from "react-router";
import { useNow } from "./api";
import { currentMessages, useM } from "./i18n";
import { Empty, Failed } from "./layout";
import { to } from "./routes";
import { isSimulated, SimulationBadge } from "./simulation";

// 一笔带双签的 REGISTER 约 12.9 KB，是链上最大的交易。交易列表里的字节条以它为满格。
const TX_BAR_MAX = 13_200;

// 小屏给时间和签名信息留出位置，完整 ID 可在详情页查看。
// 模拟标记跟着 ID，窄屏隐藏交易双方或仓单发行人时也能看到。
function ListId({ value, href, record }: { value: string; href: string; record: TxRow | AssetRow }) {
  return (
    <>
      <HashText value={value} href={href} copy={false} className="max-sm:hidden" />
      <HashText value={value} href={href} copy={false} head={4} tail={3} className="sm:hidden" />
      {isSimulated(record) && (
        <span className="ml-3 max-sm:my-1 max-sm:ml-0 max-sm:block">
          <SimulationBadge record={record} />
        </span>
      )}
    </>
  );
}

// 列在每次渲染时重建，所以直接取当前语言的文字。
export function blockColumns(now: number): Column<BlockRow>[] {
  const { common, list: m } = currentMessages();
  return [
    {
      key: "height",
      header: common.height,
      cell: (b) => (
        <Link to={to.block(b.height)} className="link num font-medium">
          {formatInt(b.height)}
        </Link>
      ),
    },
    { key: "time", header: common.time, cell: (b) => <span className="whitespace-nowrap text-fg-2">{timeAgo(b.time_ms, now)}</span> },
    {
      key: "proposer",
      header: m.proposer,
      hideBelow: "md",
      cell: (b) => <AddressTag address={b.proposer} href={to.address(b.proposer)} />,
    },
    { key: "txs", header: m.txs, align: "right", cell: (b) => <span className="num">{b.tx_count}</span> },
    {
      key: "size",
      header: common.size,
      align: "right",
      cell: (b) => <span className="num whitespace-nowrap">{formatBytes(b.block_bytes)}</span>,
    },
  ];
}

export function txColumns(now: number, opts: { self?: string } = {}): Column<TxRow>[] {
  const { common, list: m } = currentMessages();
  return [
    {
      key: "id",
      header: m.tx,
      cell: (t) => (
        <>
          <ListId value={t.txid} href={to.tx(t.txid)} record={t} />
          <span className="block text-sm text-fg-2 sm:hidden">{timeAgo(t.time_ms, now)}</span>
        </>
      ),
    },
    { key: "type", header: m.type, cell: (t) => <TxTypeTag type={t.type} /> },
    {
      key: "parties",
      header: m.parties,
      hideBelow: "lg",
      cell: (t) => (
        <span className="inline-flex items-center gap-2">
          <AddressTag address={t.sender} href={to.address(t.sender)} label={t.sender === opts.self ? m.self : undefined} />
          {t.to && (
            <>
              <ArrowRight aria-hidden size={13} className="shrink-0 text-fg-3" />
              <AddressTag address={t.to} href={to.address(t.to)} label={t.to === opts.self ? m.self : undefined} />
            </>
          )}
        </span>
      ),
    },
    {
      key: "what",
      header: m.what,
      hideBelow: "md",
      cell: (t) =>
        t.amount ? (
          <span className="num whitespace-nowrap">{formatAmount(t.amount)} RWC</span>
        ) : t.asset_id ? (
          <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-fg-2">
            {m.asset} <HashText value={t.asset_id} href={to.asset(t.asset_id)} copy={false} head={6} tail={4} />
          </span>
        ) : (
          <span className="text-fg-2">{m.keys}</span>
        ),
    },
    {
      key: "size",
      header: m.bytes,
      align: "right",
      className: "w-36",
      cell: (t) => (
        <span className="block">
          <span className="num whitespace-nowrap">{formatBytes(t.size)}</span>
          <SizeBar size={t.size} sigAlgs={t.sig_algs} max={TX_BAR_MAX} className="mt-1 ml-auto" />
        </span>
      ),
    },
    {
      key: "time",
      header: common.time,
      align: "right",
      hideBelow: "sm",
      cell: (t) => (
        <span className="whitespace-nowrap text-fg-2">
          {timeAgo(t.time_ms, now)}
          <Link to={to.block(t.height)} className="link num ml-2 max-sm:hidden">
            {formatInt(t.height)}
          </Link>
        </span>
      ),
    },
  ];
}

export function assetColumns(now: number): Column<AssetRow>[] {
  const { common, list: m } = currentMessages();
  return [
    { key: "id", header: m.asset, cell: (a) => <ListId value={a.id} href={to.asset(a.id)} record={a} /> },
    {
      key: "tier",
      header: m.tier,
      cell: (a) => (
        <>
          <TierBadge tier={a.tier} />
          <span className="block text-sm text-fg-2 sm:hidden">{retentionLabel(a.retention_days)}</span>
        </>
      ),
    },
    {
      key: "days",
      header: common.retention,
      hideBelow: "sm",
      cell: (a) => (
        <span className="whitespace-nowrap">
          {retentionLabel(a.retention_days)}
          {a.retention_days % 365 === 0 && <span className="num ml-1.5 text-fg-3 max-sm:hidden">{common.days(a.retention_days)}</span>}
        </span>
      ),
    },
    {
      key: "status",
      header: common.status,
      cell: (a) => <StatusPill tone={a.status === "active" ? "ok" : "off"}>{statusLabel(a.status)}</StatusPill>,
    },
    { key: "issuer", header: common.issuer, hideBelow: "lg", cell: (a) => <AddressTag address={a.issuer} href={to.address(a.issuer)} /> },
    { key: "holder", header: common.holder, hideBelow: "md", cell: (a) => <AddressTag address={a.holder} href={to.address(a.holder)} /> },
    {
      key: "moves",
      header: m.moves,
      align: "right",
      hideBelow: "sm",
      cell: (a) => <span className="num">{m.moveCount(a.version)}</span>,
    },
    {
      key: "time",
      header: m.updated,
      align: "right",
      hideBelow: "sm",
      cell: (a) => <span className="whitespace-nowrap text-fg-2">{timeAgo(a.updated_time_ms, now)}</span>,
    },
  ];
}

/**
 * 可以一直“加载更早的”的列表。fetchPage 收到上一页给出的游标。
 */
export function PagedTable<T>({
  queryKey,
  fetchPage,
  columns,
  rowKey,
  caption,
  emptyTitle,
  emptyHint,
}: {
  queryKey: QueryKey;
  fetchPage: (before: number | undefined) => Promise<Page<T>>;
  columns: (now: number) => Column<T>[];
  rowKey: (row: T) => string | number;
  caption: string;
  emptyTitle: string;
  emptyHint?: string;
}) {
  const now = useNow();
  const m = useM().list;
  const q = useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before,
  });
  if (q.isError && !q.data) {
    return <Failed title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />;
  }
  const rows = q.data?.pages.flatMap((p) => p.items);
  return (
    <>
      <DataTable
        caption={caption}
        columns={columns(now)}
        rows={rows}
        rowKey={rowKey}
        empty={<Empty title={emptyTitle} hint={emptyHint} />}
      />
      {q.isError ? (
        <Failed
          title={m.loadError}
          error={q.error}
          onRetry={() => void (q.isFetchNextPageError ? q.fetchNextPage() : q.refetch())}
        />
      ) : (
        <LoadMore hasMore={!!q.hasNextPage} loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()} />
      )}
    </>
  );
}
