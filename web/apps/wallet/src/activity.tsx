// 活动：本钱包提交过的交易。
import { formatBytes, formatInt, formatTime, timeAgo, txTypeLabel, type TxType } from "@eondeed/sdk";
import { cx, EmptyState, Field, Fields, HashText, SigAlgList, SizeBar, StatusPill, TierBadge, type Tone } from "@eondeed/ui";
import { ArrowRightLeft, ArrowUpRight, CircleCheckBig, ExternalLink, FilePlus2, KeyRound } from "lucide-react";
import type { ComponentType } from "react";
import { useM } from "./i18n";
import { Drawer, Money, Notice, pickText, Who } from "./kit";
import { useExplorer, useOverlay } from "./overlay";
import type { Activity, ActivityStatus, TxKind } from "./types";

const ICON: Record<TxKind, ComponentType<{ size?: number }>> = {
  register: KeyRound,
  pay: ArrowUpRight,
  issue: FilePlus2,
  transfer: ArrowRightLeft,
  redeem: CircleCheckBig,
};

const TONE: Record<ActivityStatus, Tone> = { pending: "warn", confirmed: "ok", rejected: "bad", unknown: "off" };

export function ActivityList({ items, now, empty }: { items: Activity[]; now: number; empty?: string }) {
  const m = useM();
  const { openDrawer } = useOverlay();
  if (items.length === 0) {
    return <EmptyState title={empty ?? m.activity.empty} />;
  }
  return (
    <ul className="divide-y divide-line">
      {items.map((a) => {
        const I = ICON[a.kind];
        return (
          <li key={a.txid}>
            <button
              type="button"
              onClick={() => openDrawer({ kind: "activity", item: a })}
              className="flex w-full items-center gap-3.5 px-5 py-3 text-left hover:bg-line/50"
            >
              <span className={cx("grid size-9 shrink-0 place-items-center rounded-full bg-line", a.status === "rejected" ? "text-bad" : "text-fg-2")}>
                <I size={16} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="shrink-0">{m.activity.verb[a.kind]}</span>
                  {a.to && <Who address={a.to} className="min-w-0" />}
                </span>
                <span className="mt-0.5 flex items-center gap-3 text-sm text-fg-3">
                  <span title={formatTime(a.time_ms)}>{timeAgo(a.time_ms, now)}</span>
                  {a.status !== "confirmed" && <StatusPill tone={TONE[a.status]}>{m.activity.status[a.status]}</StatusPill>}
                </span>
              </span>
              <span className="shrink-0 text-right">
                {a.amount ? <Money value={a.amount} className="font-medium" /> : a.tier ? <TierBadge tier={a.tier} /> : null}
                <span className="mt-0.5 block text-sm text-fg-3">
                  {m.common.fee} <Money value={a.fee} unit={false} />
                </span>
              </span>
            </button>
          </li>
        );
      })}
    </ul>
  );
}

export function ActivityDrawer({ item: a, onClose }: { item: Activity; onClose: () => void }) {
  const m = useM();
  const { openDrawer } = useOverlay();
  const explore = useExplorer();
  return (
    <Drawer title={txTypeLabel(a.kind.toUpperCase() as TxType)} onClose={onClose}>
      <div className="grid gap-4 p-6">
        <div className="flex items-center justify-between gap-3">
          <StatusPill tone={TONE[a.status]}>{m.activity.status[a.status]}</StatusPill>
          <span className="text-sm text-fg-2">{formatTime(a.time_ms)}</span>
        </div>
        {a.error && (
          <Notice tone="bad">
            <span className="selectable">{pickText(a.error, a.error_en)}</span>
          </Notice>
        )}
        {a.status === "unknown" && <Notice tone="warn">{m.activity.unknownNote}</Notice>}
      </div>
      <Fields className="border-y border-line">
        <Field label={m.activity.txid}>
          <HashText value={a.txid} head={12} tail={10} />
        </Field>
        <Field label={m.activity.account}>
          <Who address={a.sender} className="max-w-full flex-wrap" />
        </Field>
        {a.to && (
          <Field label={a.kind === "pay" ? m.activity.payee : a.kind === "issue" ? m.activity.holder : m.activity.transferee}>
            <Who address={a.to} className="max-w-full flex-wrap" />
          </Field>
        )}
        {a.amount && (
          <Field label={m.activity.amount}>
            <Money value={a.amount} />
          </Field>
        )}
        {a.asset_id && (
          <Field label={m.activity.asset}>
            <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
              <button type="button" className="link font-mono text-[0.86em]" onClick={() => openDrawer({ kind: "asset", id: a.asset_id as string })}>
                {a.asset_id.slice(0, 10)}…{a.asset_id.slice(-8)}
              </button>
              {a.tier && <TierBadge tier={a.tier} />}
            </span>
          </Field>
        )}
        <Field label={m.common.fee}>
          <Money value={a.fee} />
        </Field>
        <Field label={m.activity.size}>
          <span className="num">{formatBytes(a.size)}</span>
          <SizeBar size={a.size} sigAlgs={a.sig_algs} max={13_200} className="mt-1.5 max-w-56" />
        </Field>
        <Field label={m.activity.sigs}>
          <SigAlgList algs={a.sig_algs} />
        </Field>
        {a.height ? (
          <Field label={m.activity.height}>
            <span className="num">{formatInt(a.height)}</span>
          </Field>
        ) : null}
      </Fields>
      {a.status !== "rejected" && (
        <div className="p-6">
          <button type="button" className="btn" onClick={() => explore(`/tx/${a.txid}`)}>
            <ExternalLink size={15} />
            {m.common.viewInExplorer}
          </button>
        </div>
      )}
    </Drawer>
  );
}
