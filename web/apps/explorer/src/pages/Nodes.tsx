import {
  apiErrorText,
  consensusStepLabel,
  formatBytes,
  formatDuration,
  formatInt,
  nodeErrorText,
  shortHash,
  sigAlg,
  type NodeInfo,
} from "@eondeed/sdk";
import { EmptyState, ErrorState, Panel, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { useM } from "../i18n";
import { PageTitle } from "../shell";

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
      {q.isError ? (
        <Panel>
          <ErrorState title={m.loadError} detail={apiErrorText(q.error)} onRetry={() => void q.refetch()} />
        </Panel>
      ) : !nodes ? (
        <div className="grid gap-5 lg:grid-cols-2">
          <Skeleton className="h-72 w-full rounded-panel" />
          <Skeleton className="h-72 w-full rounded-panel" />
        </div>
      ) : nodes.length === 0 ? (
        <Panel>
          <EmptyState title={m.none} hint={m.noneHint} />
        </Panel>
      ) : (
        <div className="grid gap-5 lg:grid-cols-2">
          {nodes.map((n) => (
            <NodeCard key={n.url} n={n} top={top} />
          ))}
        </div>
      )}
    </>
  );
}

function NodeCard({ n, top }: { n: NodeInfo; top: number }) {
  const { common, nodes: t } = useM();
  const s = n.status;
  const c = n.consensus;
  const m = n.metrics;
  const behind = s ? top - s.height : 0;
  const connected = n.net?.peers.filter((p) => p.connected).length ?? s?.peers ?? 0;
  return (
    <Panel
      title={
        <span className="flex items-baseline gap-2.5">
          {n.name}
          <span className="font-mono text-xs font-normal text-fg-3">{n.url.replace(/^https?:\/\//, "")}</span>
        </span>
      }
      aside={
        n.ok ? (
          <StatusPill tone={behind > 2 ? "warn" : "ok"}>{behind > 2 ? t.behind(behind) : t.online}</StatusPill>
        ) : (
          <StatusPill tone="bad">{t.unreachable}</StatusPill>
        )
      }
    >
      {!n.ok || !s ? (
        <p className="text-sm text-fg-2">{n.error ? nodeErrorText(n.error) : t.noReply}</p>
      ) : (
        <div className="grid gap-5">
          <dl className="grid grid-cols-3 gap-4">
            <Num label={common.height} value={formatInt(s.height)} />
            <Num label={t.peers} value={t.peerCount(connected)} />
            <Num label={t.mempool} value={common.txCount(s.mempool_txs)} />
          </dl>

          <dl className="grid gap-2 text-sm">
            {c && (
              <Row label={t.consensus}>
                {t.consensusText(c.height, c.round, consensusStepLabel(c.step))}
                <span className="ml-2 text-fg-3">{c.validator ? t.votes : t.follows}</span>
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
              <h3 className="text-sm text-fg-2">{t.verify}</h3>
              <table className="mt-1.5 w-full text-sm">
                <thead className="sr-only">
                  <tr>
                    <th scope="col">{t.alg}</th>
                    <th scope="col">{t.count}</th>
                    <th scope="col">{t.avg}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {m.sig_verify.map((v) => (
                    <tr key={v.alg}>
                      <th scope="row" className="py-1.5 text-left font-normal">
                        {sigAlg(v.alg).short}
                      </th>
                      <td className="num py-1.5 text-right text-fg-2">{t.times(v.count)}</td>
                      <td className="num w-28 py-1.5 text-right">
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
    </Panel>
  );
}

function Num({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <dt className="text-sm text-fg-2">{label}</dt>
      <dd className="num mt-0.5 text-xl font-medium">{value}</dd>
    </div>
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
