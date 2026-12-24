import {
  formatAmount,
  formatBytes,
  formatInt,
  retentionLabel,
  STATUS_LABEL,
  timeAgo,
  type AssetRow,
  type BlockRow,
  type Page,
  type TxRow,
} from "@eondeed/sdk";
import {
  AddressTag,
  DataTable,
  EmptyState,
  ErrorState,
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
import { to } from "./routes";

// 一笔带双签的 REGISTER 约 12.9 KB，是链上最大的交易。交易列表里的字节条以它为满格。
const TX_BAR_MAX = 13_200;

export function blockColumns(now: number): Column<BlockRow>[] {
  return [
    {
      key: "height",
      header: "高度",
      cell: (b) => (
        <Link to={to.block(b.height)} className="link num font-medium">
          {formatInt(b.height)}
        </Link>
      ),
    },
    { key: "time", header: "时间", cell: (b) => <span className="whitespace-nowrap text-fg-2">{timeAgo(b.time_ms, now)}</span> },
    {
      key: "proposer",
      header: "提议者",
      hideBelow: "md",
      cell: (b) => <AddressTag address={b.proposer} href={to.address(b.proposer)} />,
    },
    { key: "txs", header: "交易", align: "right", cell: (b) => <span className="num">{b.tx_count}</span> },
    {
      key: "size",
      header: "大小",
      align: "right",
      cell: (b) => <span className="num whitespace-nowrap">{formatBytes(b.block_bytes)}</span>,
    },
    {
      key: "commit",
      header: "确认",
      hideBelow: "sm",
      cell: (b) =>
        b.total_power > 0 ? (
          <span className="whitespace-nowrap text-fg-2">
            <span className="num text-fg">
              {b.signers} / {b.total_power}
            </span>{" "}
            签名{b.round > 0 && <span className="ml-1.5 text-warn">第 {b.round} 轮</span>}
          </span>
        ) : (
          <span className="text-fg-3">没有证书</span>
        ),
    },
  ];
}

export function txColumns(now: number, opts: { self?: string } = {}): Column<TxRow>[] {
  return [
    { key: "id", header: "交易", cell: (t) => <HashText value={t.txid} href={to.tx(t.txid)} copy={false} /> },
    { key: "type", header: "类型", cell: (t) => <TxTypeTag type={t.type} /> },
    {
      key: "parties",
      header: "发送者与对方",
      hideBelow: "lg",
      cell: (t) => (
        <span className="inline-flex items-center gap-2">
          <AddressTag address={t.sender} href={to.address(t.sender)} label={t.sender === opts.self ? "本地址" : undefined} />
          {t.to && (
            <>
              <ArrowRight aria-hidden size={13} className="shrink-0 text-fg-3" />
              <AddressTag address={t.to} href={to.address(t.to)} label={t.to === opts.self ? "本地址" : undefined} />
            </>
          )}
        </span>
      ),
    },
    {
      key: "what",
      header: "内容",
      hideBelow: "md",
      cell: (t) =>
        t.amount ? (
          <span className="num whitespace-nowrap">{formatAmount(t.amount)} RWC</span>
        ) : t.asset_id ? (
          <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-fg-2">
            仓单 <HashText value={t.asset_id} href={to.asset(t.asset_id)} copy={false} head={6} tail={4} />
          </span>
        ) : (
          <span className="text-fg-2">公钥</span>
        ),
    },
    {
      key: "size",
      header: "字节",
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
      header: "时间",
      align: "right",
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
  return [
    { key: "id", header: "仓单", cell: (a) => <HashText value={a.id} href={to.asset(a.id)} copy={false} /> },
    { key: "tier", header: "签名等级", cell: (a) => <TierBadge tier={a.tier} /> },
    {
      key: "days",
      header: "存证期限",
      cell: (a) => (
        <span className="whitespace-nowrap">
          {retentionLabel(a.retention_days)}
          {a.retention_days % 365 === 0 && <span className="num ml-1.5 text-fg-3">{formatInt(a.retention_days)} 天</span>}
        </span>
      ),
    },
    {
      key: "status",
      header: "状态",
      cell: (a) => <StatusPill tone={a.status === "active" ? "ok" : "off"}>{STATUS_LABEL[a.status]}</StatusPill>,
    },
    { key: "issuer", header: "发行人", hideBelow: "lg", cell: (a) => <AddressTag address={a.issuer} href={to.address(a.issuer)} /> },
    { key: "holder", header: "持有人", hideBelow: "md", cell: (a) => <AddressTag address={a.holder} href={to.address(a.holder)} /> },
    {
      key: "moves",
      header: "流转",
      align: "right",
      hideBelow: "sm",
      cell: (a) => <span className="num">{a.version} 次</span>,
    },
    {
      key: "time",
      header: "最近变动",
      align: "right",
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
  const q = useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before,
  });
  if (q.isError) {
    return <ErrorState title="列表没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />;
  }
  const rows = q.data?.pages.flatMap((p) => p.items);
  return (
    <>
      <DataTable
        caption={caption}
        columns={columns(now)}
        rows={rows}
        rowKey={rowKey}
        empty={<EmptyState title={emptyTitle} hint={emptyHint} />}
      />
      <LoadMore hasMore={!!q.hasNextPage} loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()} />
    </>
  );
}
