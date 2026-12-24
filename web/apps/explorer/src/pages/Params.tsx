import { formatAmount, formatBytes, formatDuration, formatInt, retentionLabel, sigAlg } from "@eondeed/sdk";
import { ErrorState, Field, Fields, HashText, Panel, SigAlgChip, Skeleton, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import { useApi } from "../api";
import { to } from "../routes";
import { PageTitle } from "../shell";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

export function ParamsPage() {
  const api = useApi();
  const q = useQuery({ queryKey: ["params"], queryFn: () => api.params() });
  if (q.isError) {
    return (
      <Panel>
        <ErrorState title="链参数没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
      </Panel>
    );
  }
  const d = q.data;
  if (!d) return <Skeleton className="h-96 w-full rounded-panel" />;
  const p = d.params;
  const days = p.dual_sig_min_days;
  const rwc = (n: number) => `${formatAmount(String(n))} RWC`;

  return (
    <>
      <PageTitle title="链参数" sub="这些参数写在创世文件里，所有节点必须一致。" />
      <div className="grid gap-5">
        <Panel title="双签阈值">
          <div className="grid gap-6 md:grid-cols-[auto_1fr] md:items-center">
            <div>
              <p className="tier-gradient-text num w-fit text-[3.25rem] leading-none font-semibold tracking-tight">
                {days === 0 ? "关闭" : formatInt(days)}
                {days > 0 && <span className="ml-2 text-xl font-medium">天</span>}
              </p>
              {days > 1 && <p className="mt-2 text-fg-2">约 {retentionLabel(days)}</p>}
            </div>
            <div className="grid gap-3">
              <p className="max-w-[64ch] text-fg-2">
                {days === 0
                  ? "这条链不要求双签，所有仓单只带 ML-DSA-44 签名。"
                  : "存证期限达到这个天数的仓单，签发、转让、核销都要同时带两种签名。两种算法基于不同的数学难题，其中一种将来被攻破，另一种还能保住仓单。"}
              </p>
              <ul className="grid gap-2 sm:grid-cols-2">
                <li className="rounded-control border border-line bg-sunken p-3">
                  <TierBadge tier="single" />
                  <p className="mt-2 text-sm text-fg-2">{days > 1 ? `存证不满 ${formatInt(days)} 天` : days === 0 ? "所有仓单" : "不适用"}</p>
                  <p className="mt-1.5">
                    <SigAlgChip alg={ML} />
                  </p>
                </li>
                <li className="rounded-control border border-line bg-sunken p-3">
                  <TierBadge tier="dual" />
                  <p className="mt-2 text-sm text-fg-2">{days > 1 ? `存证满 ${formatInt(days)} 天` : days === 1 ? "所有仓单" : "不适用"}</p>
                  <p className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
                    <SigAlgChip alg={ML} />
                    <SigAlgChip alg={SLH} />
                  </p>
                </li>
              </ul>
              <p className="text-sm text-fg-3">
                双签的两份签名共 {formatBytes(sigAlg(ML).sigBytes + sigAlg(SLH).sigBytes)}，是单签的{" "}
                {((sigAlg(ML).sigBytes + sigAlg(SLH).sigBytes) / sigAlg(ML).sigBytes).toFixed(1)} 倍。
              </p>
            </div>
          </div>
        </Panel>

        <Panel title="链" flush>
          <Fields>
            <Field label="链 ID">
              <span className="font-mono text-[0.93em]">{d.chain_id}</span>
            </Field>
            <Field label="创世哈希" hint="创世文件的哈希。两个节点的创世哈希不同就不会互相同步">
              <HashText value={d.genesis_hash} full />
            </Field>
            <Field label="验证者">
              <Link to={to.validators()} className="link">
                {d.validators.length} 个
              </Link>
              <span className="ml-2 text-fg-2">总投票权 {d.validators.reduce((n, v) => n + v.power, 0)}</span>
            </Field>
          </Fields>
        </Panel>

        <Panel title="出块与容量" flush>
          <Fields>
            <Field label="出块间隔" hint="提议者等这么久再出下一块">
              <span className="num">{formatDuration(p.block_interval_ms)}</span>
            </Field>
            <Field label="区块上限">
              <span className="num">{formatBytes(p.max_block_bytes)}</span>
              <span className="ml-2 text-fg-3">
                大约能装 {formatInt(Math.floor(p.max_block_bytes / (sigAlg(ML).sigBytes + 260)))} 笔单签交易
              </span>
            </Field>
            <Field label="单笔交易上限">
              <span className="num">{formatBytes(p.max_tx_bytes)}</span>
            </Field>
          </Fields>
        </Panel>

        <Panel title="费用" flush>
          <Fields>
            <Field label="基础手续费" hint="每笔交易的固定部分。另外按交易的字节数加收">
              <span className="num">{rwc(p.base_fee)}</span>
            </Field>
            <Field label="登记费" hint="登记公钥要占用链上空间，单独收一笔">
              <span className="num">{rwc(p.register_fee)}</span>
            </Field>
            <Field label="出块奖励">
              <span className="num">{rwc(p.block_reward)}</span>
            </Field>
          </Fields>
        </Panel>
      </div>
    </>
  );
}
