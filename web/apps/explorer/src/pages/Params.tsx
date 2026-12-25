import { formatAmount, formatBytes, formatDuration, formatInt, retentionLabel, sigAlg } from "@eondeed/sdk";
import { HashText, SigAlgChip, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import { useApi } from "../api";
import { useM } from "../i18n";
import { Failed, Field, Fields, Loading, PageTitle, Section } from "../layout";
import { to } from "../routes";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

export function ParamsPage() {
  const { common, params: m } = useM();
  const api = useApi();
  const q = useQuery({ queryKey: ["params"], queryFn: () => api.params() });
  if (q.isError) {
    return (
      <Section>
        <Failed page title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />
      </Section>
    );
  }
  const d = q.data;
  if (!d) return <Loading />;
  const p = d.params;
  const days = p.dual_sig_min_days;
  const dualBytes = sigAlg(ML).sigBytes + sigAlg(SLH).sigBytes;
  const rwc = (n: number) => `${formatAmount(String(n))} RWC`;

  return (
    <>
      <PageTitle title={m.title} sub={m.sub} />
      <Section title={m.threshold}>
        <div className="split lg:items-start">
          <div>
            <p className="num heading text-brand-text text-[min(17vw,7.5rem)] whitespace-nowrap">
              {days === 0 ? m.off : formatInt(days)}
              {days > 0 && <span className="ml-3 text-[0.35em]">{m.dayUnit}</span>}
            </p>
            {days > 1 && <p className="mt-1 text-fg-2">{common.about(retentionLabel(days))}</p>}
          </div>
          <div className="grid gap-6">
            <p className="lede">
              {days === 0
                ? m.offText
                : m.onText}
            </p>
            <ul className="grid gap-4 sm:grid-cols-2">
              <li className="tile">
                <TierBadge tier="single" />
                <p className="mt-3 text-fg-2">{days > 1 ? m.below(days) : days === 0 ? m.every : m.na}</p>
                <p className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
                  <SigAlgChip alg={ML} />
                </p>
              </li>
              <li className="tile">
                <TierBadge tier="dual" />
                <p className="mt-3 text-fg-2">{days > 1 ? m.atLeast(days) : days === 1 ? m.every : m.na}</p>
                <p className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
                  <SigAlgChip alg={ML} />
                  <SigAlgChip alg={SLH} />
                </p>
              </li>
            </ul>
            <p className="text-fg-2">
              {m.ratio(formatBytes(dualBytes), (dualBytes / sigAlg(ML).sigBytes).toFixed(1))}
            </p>
          </div>
        </div>
      </Section>

      <Section tone="band" title={m.chain}>
        <Fields>
          <Field label={m.chainId}>
            <span className="font-mono text-[0.93em]">{d.chain_id}</span>
          </Field>
          <Field label={m.genesis} hint={m.genesisHint}>
            <HashText value={d.genesis_hash} full />
          </Field>
          <Field label={m.validators}>
            <Link to={to.validators()} className="link">
              {m.validatorCount(d.validators.length)}
            </Link>
            <span className="ml-2 text-fg-2">{m.totalPower(d.validators.reduce((n, v) => n + v.power, 0))}</span>
          </Field>
        </Fields>
      </Section>

      <Section title={m.capacity}>
        <Fields>
          <Field label={m.interval} hint={m.intervalHint}>
            <span className="num">{formatDuration(p.block_interval_ms)}</span>
          </Field>
          <Field label={m.maxBlock}>
            <span className="num">{formatBytes(p.max_block_bytes)}</span>
            <span className="ml-2 text-fg-3">
              {m.fits(Math.floor(p.max_block_bytes / (sigAlg(ML).sigBytes + 260)))}
            </span>
          </Field>
          <Field label={m.maxTx}>
            <span className="num">{formatBytes(p.max_tx_bytes)}</span>
          </Field>
        </Fields>
      </Section>

      <Section tone="band" title={m.fees}>
        <Fields>
          <Field label={m.baseFee} hint={m.baseFeeHint}>
            <span className="num">{rwc(p.base_fee)}</span>
          </Field>
          <Field label={m.registerFee} hint={m.registerFeeHint}>
            <span className="num">{rwc(p.register_fee)}</span>
          </Field>
          <Field label={m.reward}>
            <span className="num">{rwc(p.block_reward)}</span>
          </Field>
        </Fields>
      </Section>
    </>
  );
}
