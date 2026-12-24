import { ApiError, apiErrorText, formatBytes, formatDuration, formatInt, formatTime, timeAgo } from "@eondeed/sdk";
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
import { useM } from "../i18n";
import { txColumns } from "../lists";
import { to } from "../routes";
import { PageTitle } from "../shell";

export function BlockPage() {
  const { common, block: m } = useM();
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
            title={m.missing}
            hint={m.missingHint}
            action={<Link to={to.blocks()} className="link">{m.seeAll}</Link>}
          />
        ) : (
          <ErrorState title={m.loadError} detail={apiErrorText(q.error)} onRetry={() => void q.refetch()} />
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
        title={m.title(<span className="num">{formatInt(h.height)}</span>)}
        sub={common.timeAndAgo(formatTime(h.time_ms), timeAgo(h.time_ms, now))}
        aside={
          <nav aria-label={m.neighbors} className="flex gap-2">
            <StepLink href={h.height > 1 ? to.block(h.height - 1) : undefined} label={m.prev}>
              <ChevronLeft size={16} />
            </StepLink>
            <StepLink href={h.height < head ? to.block(h.height + 1) : undefined} label={m.next}>
              <ChevronRight size={16} />
            </StepLink>
          </nav>
        }
      />
      <div className="grid gap-5">
        <Panel flush>
          <Fields>
            <Field label={m.id}>
              <HashText value={b.id} full />
            </Field>
            <Field label={m.proposer}>
              <AddressTag address={h.proposer} href={to.address(h.proposer)} copy />
            </Field>
            {b.indexed && b.interval_ms > 0 && (
              <Field label={m.sincePrev}>
                <span className="num">{formatDuration(b.interval_ms)}</span>
              </Field>
            )}
            <Field label={m.commit} hint={m.commitHint}>
              {c ? (
                <div className="grid max-w-lg gap-2">
                  <p>{m.commitText(c.round, c.signers.length, c.power, c.total_power)}</p>
                  <Meter value={c.power} max={c.total_power} mark={2 / 3} tone="ok" label={m.signerPower} />
                  <ul className="mt-1 flex flex-wrap gap-x-5 gap-y-1.5">
                    {c.signers.map((v) => (
                      <li key={v}>
                        <AddressTag address={v} href={to.address(v)} />
                      </li>
                    ))}
                  </ul>
                </div>
              ) : (
                <span className="text-fg-2">{m.noCommit}</span>
              )}
            </Field>
            <Field label={common.size}>
              <div className="max-w-lg">
                <p className="num">{formatBytes(b.block_bytes)}</p>
                <div
                  role="img"
                  aria-label={m.sizeLabel(formatBytes(b.tx_bytes), formatBytes(b.last_commit_bytes), formatBytes(headerBytes))}
                  className="mt-2 flex h-2 gap-px overflow-hidden rounded-full bg-line"
                >
                  <span className="bg-fg" style={{ flexGrow: b.tx_bytes }} />
                  <span className="bg-fg-3" style={{ flexGrow: b.last_commit_bytes }} />
                  <span className="bg-body-bytes" style={{ flexGrow: headerBytes }} />
                </div>
                <ul className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-sm text-fg-2">
                  <li>
                    <Dot className="bg-fg" />
                    {m.txs} <span className="num text-fg">{formatBytes(b.tx_bytes)}</span>
                  </li>
                  <li>
                    <Dot className="bg-fg-3" />
                    {m.lastCommit} <span className="num text-fg">{formatBytes(b.last_commit_bytes)}</span>
                  </li>
                  <li>
                    <Dot className="bg-body-bytes" />
                    {m.header} <span className="num text-fg">{formatBytes(headerBytes)}</span>
                  </li>
                </ul>
              </div>
            </Field>
          </Fields>
        </Panel>

        <Panel
          title={<>{m.txs} <span className="num text-fg-2">{common.txCount(b.tx_count)}</span></>}
          aside={b.tx_count > 0 ? <SizeLegend /> : undefined}
          flush
        >
          {b.indexed ? (
            <DataTable
              caption={m.txsIn(h.height)}
              columns={txColumns(now).filter((c) => c.key !== "time")}
              rows={b.txs}
              rowKey={(t) => t.txid}
              empty={<EmptyState title={m.empty} hint={m.emptyHint} />}
            />
          ) : (
            <ul className="divide-y divide-line">
              {b.txids.map((id) => (
                <li key={id} className="px-5 py-2.5">
                  <HashText value={id} href={to.tx(id)} head={24} tail={12} />
                </li>
              ))}
              {b.txids.length === 0 && <EmptyState title={m.empty} />}
            </ul>
          )}
        </Panel>

        <Panel title={m.header} flush>
          <Fields>
            <Field label={m.prev}>
              <HashText value={h.prev_hash} href={h.height > 1 ? to.block(h.prev_hash) : undefined} full />
            </Field>
            <Field label={m.txRoot} hint={m.txRootHint}>
              <HashText value={h.tx_root} full />
            </Field>
            <Field label={m.stateRoot} hint={m.stateRootHint}>
              <HashText value={h.state_root} full />
            </Field>
            <Field label={m.validators}>
              <HashText value={h.validators_hash} full />
            </Field>
            <Field label={m.nextValidators}>
              <HashText value={h.next_validators_hash} full />
            </Field>
            <Field label={m.lastCommitHash}>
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
