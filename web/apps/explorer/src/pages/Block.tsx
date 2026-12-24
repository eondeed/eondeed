import { ApiError, formatBytes, formatDuration, formatInt, formatTime, timeAgo } from "@eondeed/sdk";
import {
  AddressTag,
  DataTable,
  EmptyState,
  ErrorState,
  Field,
  Fields,
  HashText,
  Meter,
  Panel,
  SizeLegend,
  Skeleton,
} from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { Link, useParams } from "react-router";
import { useApi, useNow } from "../api";
import { txColumns } from "../lists";
import { to } from "../routes";
import { PageTitle } from "../shell";

export function BlockPage() {
  const { ref = "" } = useParams();
  const api = useApi();
  const now = useNow();
  const q = useQuery({ queryKey: ["block", ref], queryFn: () => api.block(ref) });
  const summary = useQuery({ queryKey: ["summary"], queryFn: () => api.summary() });

  if (q.isError) {
    const missing = q.error instanceof ApiError && q.error.notFound;
    return (
      <Panel>
        {missing ? (
          <EmptyState
            title="没有这个区块"
            hint="高度可能超过了链头，或者这个 ID 不是区块 ID。"
            action={<Link to={to.blocks()} className="link">查看全部区块</Link>}
          />
        ) : (
          <ErrorState title="区块没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
        )}
      </Panel>
    );
  }
  const b = q.data;
  if (!b) return <Skeleton className="h-96 w-full rounded-panel" />;

  const h = b.header;
  const head = summary.data?.height ?? h.height;
  const headerBytes = Math.max(0, b.block_bytes - b.tx_bytes - b.last_commit_bytes);
  const c = b.commit;

  return (
    <>
      <PageTitle
        title={<>区块 <span className="num">{formatInt(h.height)}</span></>}
        sub={`${formatTime(h.time_ms)}，${timeAgo(h.time_ms, now)}`}
        aside={
          <nav aria-label="相邻区块" className="flex gap-2">
            <StepLink href={h.height > 1 ? to.block(h.height - 1) : undefined} label="上一块">
              <ChevronLeft size={16} />
            </StepLink>
            <StepLink href={h.height < head ? to.block(h.height + 1) : undefined} label="下一块">
              <ChevronRight size={16} />
            </StepLink>
          </nav>
        }
      />
      <div className="grid gap-5">
        <Panel flush>
          <Fields>
            <Field label="区块 ID">
              <HashText value={b.id} full />
            </Field>
            <Field label="提议者">
              <AddressTag address={h.proposer} href={to.address(h.proposer)} copy />
            </Field>
            {b.indexed && b.interval_ms > 0 && (
              <Field label="距上一块">
                <span className="num">{formatDuration(b.interval_ms)}</span>
              </Field>
            )}
            <Field label="确认" hint="确认这个区块的提交证书">
              {c ? (
                <div className="grid max-w-lg gap-2">
                  <p>
                    第 <span className="num">{c.round}</span> 轮确认，
                    <span className="num">{c.signers.length}</span> 个验证者签名，投票权{" "}
                    <span className="num">
                      {c.power} / {c.total_power}
                    </span>
                  </p>
                  <Meter value={c.power} max={c.total_power} mark={2 / 3} tone="ok" label="签名者的投票权" />
                  <ul className="mt-1 flex flex-wrap gap-x-5 gap-y-1.5">
                    {c.signers.map((v) => (
                      <li key={v}>
                        <AddressTag address={v} href={to.address(v)} />
                      </li>
                    ))}
                  </ul>
                </div>
              ) : (
                <span className="text-fg-2">节点上没有这个区块的提交证书。</span>
              )}
            </Field>
            <Field label="大小">
              <div className="max-w-lg">
                <p className="num">{formatBytes(b.block_bytes)}</p>
                <div
                  role="img"
                  aria-label={`交易 ${formatBytes(b.tx_bytes)}，上一块的提交证书 ${formatBytes(b.last_commit_bytes)}，区块头 ${formatBytes(headerBytes)}`}
                  className="mt-2 flex h-2 gap-px overflow-hidden rounded-full bg-line"
                >
                  <span className="bg-fg-2" style={{ flexGrow: b.tx_bytes }} />
                  <span className="bg-fg-3" style={{ flexGrow: b.last_commit_bytes }} />
                  <span className="bg-body-bytes" style={{ flexGrow: headerBytes }} />
                </div>
                <ul className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-sm text-fg-2">
                  <li>
                    <Dot className="bg-fg-2" />
                    交易 <span className="num text-fg">{formatBytes(b.tx_bytes)}</span>
                  </li>
                  <li>
                    <Dot className="bg-fg-3" />
                    上一块的提交证书 <span className="num text-fg">{formatBytes(b.last_commit_bytes)}</span>
                  </li>
                  <li>
                    <Dot className="bg-body-bytes" />
                    区块头 <span className="num text-fg">{formatBytes(headerBytes)}</span>
                  </li>
                </ul>
              </div>
            </Field>
          </Fields>
        </Panel>

        <Panel
          title={<>交易 <span className="num text-fg-2">{b.tx_count} 笔</span></>}
          aside={b.tx_count > 0 ? <SizeLegend /> : undefined}
          flush
        >
          {b.indexed ? (
            <DataTable
              caption={`区块 ${h.height} 里的交易`}
              columns={txColumns(now).filter((c) => c.key !== "time")}
              rows={b.txs}
              rowKey={(t) => t.txid}
              empty={<EmptyState title="这是一个空块" hint="出块时交易池里没有交易。空块照常推进链的高度。" />}
            />
          ) : (
            <ul className="divide-y divide-line">
              {b.txids.map((id) => (
                <li key={id} className="px-5 py-2.5">
                  <HashText value={id} href={to.tx(id)} head={24} tail={12} />
                </li>
              ))}
              {b.txids.length === 0 && <EmptyState title="这是一个空块" />}
            </ul>
          )}
        </Panel>

        <Panel title="区块头" flush>
          <Fields>
            <Field label="上一块">
              <HashText value={h.prev_hash} href={h.height > 1 ? to.block(h.prev_hash) : undefined} full />
            </Field>
            <Field label="交易根" hint="块内全部交易的默克尔根">
              <HashText value={h.tx_root} full />
            </Field>
            <Field label="状态根" hint="执行完这个区块后的状态树根">
              <HashText value={h.state_root} full />
            </Field>
            <Field label="验证者集合">
              <HashText value={h.validators_hash} full />
            </Field>
            <Field label="下一验证者集合">
              <HashText value={h.next_validators_hash} full />
            </Field>
            <Field label="上一块的证书">
              <HashText value={h.last_commit_hash} full />
            </Field>
          </Fields>
        </Panel>
      </div>
    </>
  );
}

function Dot({ className }: { className: string }) {
  return <span aria-hidden className={`mr-1.5 inline-block size-2 rounded-[2px] ${className}`} />;
}

function StepLink({ href, label, children }: { href?: string; label: string; children: React.ReactNode }) {
  const cls = "grid size-9 place-items-center rounded-control border border-line";
  return href ? (
    <Link to={href} aria-label={label} title={label} className={`${cls} text-fg-2 hover:border-line-strong hover:text-fg`}>
      {children}
    </Link>
  ) : (
    <span aria-disabled className={`${cls} text-fg-3 opacity-40`}>
      {children}
    </span>
  );
}
