import {
  CONSENSUS_STEPS,
  consensusStepLabel,
  formatInt,
  shortHash,
  type BlockRow,
  type ConsensusState,
  type Summary,
  type ValidatorRow,
} from "@eondeed/sdk";
import { cx, Identicon } from "@eondeed/ui";
import { Link } from "react-router";
import { useNow } from "./api";
import { useM } from "./i18n";
import { to } from "./routes";

/** 验证者再多，首屏就放不下了，只留轮到的那一个。 */
const MAX_VALIDATORS = 8;

/**
 * 正在形成的下一个区块：等到出块时间，提议，两轮投票，确认；下面是轮到哪个验证者提议。
 * 大部分时间在等出块，所以等待也画成一段，跟着时间走。
 */
export function NextBlock({
  state,
  summary,
  validators,
  blocks,
}: {
  state: ConsensusState;
  summary: Summary;
  validators: ValidatorRow[];
  blocks: BlockRow[];
}) {
  const m = useM().home;
  const now = useNow();
  const at = CONSENSUS_STEPS.indexOf(state.step as (typeof CONSENSUS_STEPS)[number]);
  // 共识和概况分两次取，刚出块时可能差一个高度，这时从零算起。
  const waited = state.height === summary.height + 1 ? Math.max(0, now - summary.time_ms) : 0;
  const votes = (power: number) => (state.total_power > 0 ? power / state.total_power : 0);
  const fill = (i: number) => {
    if (at !== i) return at > i ? 1 : 0;
    const step = CONSENSUS_STEPS[i];
    return step === "prevote" ? votes(state.prevote_power) : step === "precommit" ? votes(state.precommit_power) : 1;
  };

  const last = new Map(blocks.map((b) => [b.proposer, b.height]));
  const shown = validators.length > MAX_VALIDATORS ? validators.filter((v) => v.operator === state.proposer) : inTurn(validators, last);

  return (
    <section aria-label={m.next} className="next">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <h2 className="heading t-3">
          {m.next} <span className="num">{formatInt(state.height)}</span>
        </h2>
        {state.round > 0 && <p className="text-warn">{m.roundChanged(state.round)}</p>}
      </div>

      {/* 换高度时整条重画，不让进度条倒着退回去。 */}
      <ol key={state.height} className="next-steps">
        <Step
          label={at < 0 && waited >= 1000 ? m.waited(Math.floor(waited / 1000)) : m.waiting}
          fill={at < 0 ? Math.min(1, waited / Math.max(1, summary.params.block_interval_ms)) : 1}
          current={at < 0}
        />
        {CONSENSUS_STEPS.map((s, i) => (
          <Step key={s} label={consensusStepLabel(s)} fill={fill(i)} current={at === i} />
        ))}
      </ol>

      <ul className="next-validators">
        {shown.map((v) => {
          const turn = v.operator === state.proposer;
          const height = last.get(v.operator);
          return (
            <li key={v.operator}>
              <Link to={to.address(v.operator)} title={v.operator} aria-current={turn || undefined} className="next-validator">
                <Identicon value={v.operator} size={26} />
                <span className="min-w-0">
                  <span className="block truncate font-mono text-[0.86em]">{shortHash(v.operator, 6, 4)}</span>
                  <span className="num block truncate text-sm text-fg-2">{turn ? m.turn : height === undefined ? "—" : m.proposed(formatInt(height))}</span>
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function Step({ label, fill, current }: { label: string; fill: number; current: boolean }) {
  return (
    <li aria-current={current ? "step" : undefined}>
      <span aria-hidden className="next-bar">
        <span style={{ transform: `scaleX(${fill})` }} />
      </span>
      <span className={cx("num mt-2 block text-sm whitespace-nowrap", current ? "text-fg" : "text-fg-2")}>{label}</span>
    </li>
  );
}

/** 投票权都一样时，提议者按固定的顺序轮换。照这个顺序排，亮着的一格就从左往右走。 */
function inTurn(validators: ValidatorRow[], last: Map<string, number>): ValidatorRow[] {
  const slot = new Map(validators.map((v) => [v.operator, (last.get(v.operator) ?? NaN) % validators.length]));
  const regular =
    validators.every((v) => v.power === validators[0]?.power) &&
    new Set(slot.values()).size === validators.length &&
    ![...slot.values()].some(Number.isNaN);
  return regular ? [...validators].sort((a, b) => (slot.get(a.operator) ?? 0) - (slot.get(b.operator) ?? 0)) : validators;
}
