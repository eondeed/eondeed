import {
  CONSENSUS_STEP_LABEL,
  formatBytes,
  formatDuration,
  formatInt,
  shortHash,
  sigAlg,
  type NodeInfo,
} from "@eondeed/sdk";
import { EmptyState, ErrorState, Panel, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { PageTitle } from "../shell";

export function NodesPage() {
  const api = useApi();
  const q = useQuery({ queryKey: ["nodes"], queryFn: () => api.nodes(), refetchInterval: 1000, staleTime: 0 });
  const nodes = q.data?.items;
  const top = nodes ? Math.max(0, ...nodes.map((n) => n.status?.height ?? 0)) : 0;
  const up = nodes?.filter((n) => n.ok).length ?? 0;

  return (
    <>
      <PageTitle
        title="节点"
        sub={
          nodes
            ? `浏览器后端连着 ${nodes.length} 个节点，${up} 个在线。每秒刷新一次。`
            : "浏览器后端连接的各个节点。"
        }
      />
      {q.isError ? (
        <Panel>
          <ErrorState title="节点状态没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
        </Panel>
      ) : !nodes ? (
        <div className="grid gap-5 lg:grid-cols-2">
          <Skeleton className="h-72 w-full rounded-panel" />
          <Skeleton className="h-72 w-full rounded-panel" />
        </div>
      ) : nodes.length === 0 ? (
        <Panel>
          <EmptyState title="没有配置节点" hint="启动 rwascan 时用 --rpc 给出节点地址，多个地址用逗号隔开。" />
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
          <StatusPill tone={behind > 2 ? "warn" : "ok"}>{behind > 2 ? `落后 ${behind} 块` : "在线"}</StatusPill>
        ) : (
          <StatusPill tone="bad">连不上</StatusPill>
        )
      }
    >
      {!n.ok || !s ? (
        <p className="text-sm text-fg-2">{n.error ?? "节点没有回应。"}</p>
      ) : (
        <div className="grid gap-5">
          <dl className="grid grid-cols-3 gap-4">
            <Num label="高度" value={formatInt(s.height)} />
            <Num label="对端" value={`${connected} 个`} />
            <Num label="交易池" value={`${formatInt(s.mempool_txs)} 笔`} />
          </dl>

          <dl className="grid gap-2 text-sm">
            {c && (
              <Row label="共识">
                高度 <span className="num">{formatInt(c.height)}</span>，第 <span className="num">{c.round}</span> 轮，
                {CONSENSUS_STEP_LABEL[c.step as keyof typeof CONSENSUS_STEP_LABEL] ?? c.step}
                <span className="ml-2 text-fg-3">{c.validator ? "参与投票" : "只跟随，不投票"}</span>
              </Row>
            )}
            {n.net && (
              <Row label="节点 ID">
                <span className="font-mono text-[0.86em]" title={n.net.node_id}>
                  {shortHash(n.net.node_id, 10, 8)}
                </span>
              </Row>
            )}
            <Row label="应答耗时">
              <span className="num">{n.latency_ms} 毫秒</span>
            </Row>
            {m && (
              <>
                <Row label="已运行">
                  <span className="num">{formatDuration(m.uptime_ms)}</span>
                </Row>
                <Row label="数据库">
                  <span className="num">{formatBytes(m.disk_bytes)}</span>
                </Row>
                <Row label="网络流量">
                  收 <span className="num">{formatBytes(m.p2p_in_bytes)}</span>，发{" "}
                  <span className="num">{formatBytes(m.p2p_out_bytes)}</span>
                </Row>
              </>
            )}
          </dl>

          {m?.sig_verify && m.sig_verify.length > 0 && (
            <div>
              <h3 className="text-sm text-fg-2">验签</h3>
              <table className="mt-1.5 w-full text-sm">
                <thead className="sr-only">
                  <tr>
                    <th scope="col">算法</th>
                    <th scope="col">次数</th>
                    <th scope="col">平均耗时</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {m.sig_verify.map((v) => (
                    <tr key={v.alg}>
                      <th scope="row" className="py-1.5 text-left font-normal">
                        {sigAlg(v.alg).short}
                      </th>
                      <td className="num py-1.5 text-right text-fg-2">{formatInt(v.count)} 次</td>
                      <td className="num w-28 py-1.5 text-right">
                        {v.count > 0 ? `${(v.total_us / v.count).toFixed(0)} 微秒` : "—"}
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
    <div className="grid grid-cols-[5rem_1fr] gap-3">
      <dt className="text-fg-2">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}
