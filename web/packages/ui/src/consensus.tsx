import { CONSENSUS_STEPS, consensusStepLabel, formatInt, type ConsensusState } from "@eondeed/sdk";
import { Check } from "lucide-react";
import { cx, Meter } from "./core";
import { useMessages } from "./i18n";
import { uiText } from "./text";

/**
 * 一个高度上的共识进度：提议 → 预投票 → 预提交 → 确认。
 * 两条进度条是已收到的投票权，标线在三分之二处：越过标线才能进入下一步。
 */
export function ConsensusSteps({ state, className }: { state: ConsensusState; className?: string }) {
  const m = useMessages(uiText);
  const at = CONSENSUS_STEPS.indexOf(state.step as (typeof CONSENSUS_STEPS)[number]);
  return (
    <div className={className}>
      <p className="text-sm text-fg-2">
        {m.confirming} <span className="num text-fg">{formatInt(state.height)}</span>
        {state.round > 0 ? (
          <span className="ml-2 text-warn">{m.roundChanged(state.round)}</span>
        ) : (
          <span className="ml-2">{m.round(0)}</span>
        )}
      </p>
      <ol className="mt-3 grid grid-cols-4 gap-1.5">
        {CONSENSUS_STEPS.map((s, i) => {
          const done = at > i;
          const now = at === i;
          return (
            <li key={s} aria-current={now ? "step" : undefined}>
              <span className={cx("block h-1 rounded-full", done ? "bg-ok" : now ? "bg-fg" : "bg-line")} />
              <span className={cx("mt-1.5 flex items-center gap-1 text-sm", now ? "text-fg" : done ? "text-fg-2" : "text-fg-3")}>
                {done && <Check aria-hidden size={12} className="text-ok" />}
                {consensusStepLabel(s)}
              </span>
            </li>
          );
        })}
      </ol>
      <dl className="mt-4 grid gap-3 text-sm">
        {(
          [
            [m.prevote, state.prevote_power],
            [m.precommit, state.precommit_power],
          ] as const
        ).map(([label, power]) => (
          <div key={label} className="grid grid-cols-[5rem_1fr_auto] items-center gap-3">
            <dt className="text-fg-2">{label}</dt>
            <dd className="contents">
              <Meter
                value={power}
                max={state.total_power}
                mark={2 / 3}
                tone={power * 3 > state.total_power * 2 ? "ok" : "fg"}
                label={m.votePower(label)}
              />
              <span className="num text-fg-2">
                {power} / {state.total_power}
              </span>
            </dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
