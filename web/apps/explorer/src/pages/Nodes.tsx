import {
  consensusStepLabel,
  formatBytes,
  formatDuration,
  formatInt,
  nodeErrorText,
  shortHash,
  sigAlg,
  type NodeInfo,
} from "@eondeed/sdk";
import { Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { useM } from "../i18n";
import { Empty, Failed, PageTitle, Section, Stat } from "../layout";

export function NodesPage() {
  const m = useM().nodes;
  const api = useApi();
  const q = useQuery({ queryKey: ["nodes"], queryFn: () => api.nodes(), refetchInterval: 1000, staleTime: 0 });
  const nodes = q.data?.items;
  const top = nodes ? Math.max(0, ...nodes.map((n) => n.status?.height ?? 0)) : 0;
  const up = nodes?.filter((n) => n.ok).length ?? 0;

  return (
    <>
      <PageTitle
        title={m.title}
        sub={
          nodes
            ? m.sub(nodes.length, up)
            : m.subLoading
        }
      />
      <Section>
        {q.isError ? (
          <Failed title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />
        ) : !nodes ? (
          <div className="grid gap-4 lg:grid-cols-2">
            <Skeleton className="h-96 w-full rounded-control" />
            <Skeleton className="h-96 w-full rounded-control" />
          </div>
        ) : nodes.length === 0 ? (
          <Empty title={m.none} hint={m.noneHint} />
        ) : (
          <div className="grid gap-4 lg:grid-cols-2">
            {nodes.map((n) => (
              <NodeTile key={n.url} n={n} top={top} />
            ))}
          </div>
        )}
      </Section>
    </>
  );
}

function NodeTile({ n, top }: { n: NodeInfo; top: number }) {
  const { common, nodes: t } = useM();
  const s = n.status;
  const c = n.consensus;
  const m = n.metrics;
  const behind = s ? top - s.height : 0;
  const connected = n.net?.peers.filter((p) => p.connected).length ?? s?.peers ?? 0;
  return (
    <section aria-label={n.name} className="tile">
      <header className="mb-5 flex flex-wrap items-baseline gap-x-4 gap-y-1">
        <h2 className="heading t-2">{n.name}</h2>
        <span className="font-mono text-sm text-fg-2">{n.url.replace(/^https?:\/\//, "")}</span>
        <span className="ml-auto">
          {n.ok ? (
            <StatusPill tone={behind > 2 ? "warn" : "ok"}>{behind > 2 ? t.behind(behind) : t.online}</StatusPill>
          ) : (
            <StatusPill tone="bad">{t.unreachable}</StatusPill>
          )}
        </span>
      </header>
      {!n.ok || !s ? (
        <p className="text-fg-2">{n.error ? nodeErrorText(n.error) : t.noReply}</p>
      ) : (
        <div className="grid gap-6">
          <dl className="grid grid-cols-3 gap-4">
            <Stat label={common.height} value={formatInt(s.height)} />
            <Stat label={t.peers} value={t.peerCount(connected)} />
            <Stat label={t.mempool} value={common.txCount(s.mempool_txs)} />
          </dl>

          <dl className="grid gap-2">
            {c && (
              <Row label={t.consensus}>
                {t.consensusText(c.height, c.round, consensusStepLabel(c.step))}
                <span className="ml-2 text-fg-2">{c.validator ? t.votes : t.follows}</span>
              </Row>
            )}
            {n.net && (
              <Row label={t.id}>
                {/* 单节点运行、没有联网时，节点返回的 ID 是空的。 */}
                {n.net.node_id ? (
                  <span className="font-mono text-[0.86em]" title={n.net.node_id}>
                    {shortHash(n.net.node_id, 10, 8)}
                  </span>
                ) : (
                  <span className="text-fg-3">{t.noId}</span>
                )}
              </Row>
            )}
            <Row label={t.latency}>
              <span className="num">{t.ms(n.latency_ms)}</span>
            </Row>
            {m && (
              <>
                <Row label={t.uptime}>
                  <span className="num">{formatDuration(m.uptime_ms)}</span>
                </Row>
                <Row label={t.db}>
                  <span className="num">{formatBytes(m.disk_bytes)}</span>
                </Row>
                <Row label={t.traffic}>{t.trafficText(m.p2p_in_bytes, m.p2p_out_bytes)}</Row>
              </>
            )}
          </dl>

          {m?.sig_verify && m.sig_verify.length > 0 && (
            <div>
              <h3 className="font-semibold">{t.verify}</h3>
              <table className="mt-2 w-full">
                <thead className="sr-only">
                  <tr>
                    <th scope="col">{t.alg}</th>
                    <th scope="col">{t.count}</th>
                    <th scope="col">{t.avg}</th>
                  </tr>
                </thead>
                <tbody>
                  {m.sig_verify.map((v) => (
                    <tr key={v.alg} className="border-t border-line-strong">
                      <th scope="row" className="py-2 text-left font-normal">
                        {sigAlg(v.alg).short}
                      </th>
                      <td className="num py-2 text-right text-fg-2">{t.times(v.count)}</td>
                      <td className="num w-28 py-2 text-right">
                        {v.count > 0 ? t.us((v.total_us / v.count).toFixed(0)) : "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[6.5rem_1fr] gap-3">
      <dt className="text-fg-2">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}
