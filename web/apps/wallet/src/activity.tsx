// 活动：本钱包提交过的交易。
import { formatBytes, formatInt, formatTime, timeAgo, txTypeLabel, type TxType } from "@eondeed/sdk";
import { HashText, SigAlgList, SizeBar, StatusPill, TierBadge, type Tone } from "@eondeed/ui";
import { ArrowRightLeft, ArrowUpRight, CircleCheckBig, ExternalLink, FilePlus2, KeyRound } from "lucide-react";
import type { ComponentType } from "react";
import { useM } from "./i18n";
import { Drawer, Empty, Field, Fields, Money, Notice, pickText, Who } from "./kit";
import { useExplorer, useOverlay } from "./overlay";
import type { Activity, ActivityStatus, TxKind } from "./types";

const ICON: Record<TxKind, ComponentType<{ size?: number; className?: string }>> = {
  register: KeyRound,
  pay: ArrowUpRight,
  issue: FilePlus2,
  transfer: ArrowRightLeft,
  redeem: CircleCheckBig,
};

const TONE: Record<ActivityStatus, Tone> = { pending: "warn", confirmed: "ok", rejected: "bad", unknown: "off" };

const kindLabel = (kind: TxKind) => txTypeLabel(kind.toUpperCase() as TxType);

export function ActivityList({ items, now, empty }: { items: Activity[]; now: number; empty?: string }) {
  const m = useM();
  const { openDrawer } = useOverlay();
  if (items.length === 0) return <Empty title={empty ?? m.activity.empty} />;
  const none = <span className="text-fg-3">—</span>;
  return (
    <div className="list-wrap">
      <table className="list">
        <caption className="sr-only">{m.accounts.activity}</caption>
        <thead>
          <tr>
            <th scope="col">{m.flow.op}</th>
            <th scope="col">{m.activity.party}</th>
            <th scope="col">{m.activity.what}</th>
            <th scope="col" className="minor">
              {m.common.fee}
            </th>
            <th scope="col">{m.assets.status}</th>
            <th scope="col">{m.activity.time}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((a) => {
            const I = ICON[a.kind];
            return (
              <tr key={a.txid} onClick={() => openDrawer({ kind: "activity", item: a })}>
                <td>
                  <span className="inline-flex items-center gap-2.5 whitespace-nowrap">
                    <I size={17} className="text-fg-2" />
                    <button type="button" className="link">
                      {kindLabel(a.kind)}
                    </button>
                  </span>
                </td>
                <td>{a.to ? <Who address={a.to} brief className="max-w-[max(13rem,26cqi)]" /> : none}</td>
                <td className="whitespace-nowrap">{a.amount ? <Money value={a.amount} className="font-semibold" /> : a.tier ? <TierBadge tier={a.tier} /> : none}</td>
                <td className="minor">
                  <Money value={a.fee} unit={false} className="text-fg-2" />
                </td>
                <td>
                  <StatusPill tone={TONE[a.status]}>{m.activity.status[a.status]}</StatusPill>
                </td>
                <td className="whitespace-nowrap text-fg-2" title={formatTime(a.time_ms)}>
                  {timeAgo(a.time_ms, now)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function ActivityDrawer({ item: a, onClose }: { item: Activity; onClose: () => void }) {
  const m = useM();
  const { openDrawer } = useOverlay();
  const explore = useExplorer();
  return (
    <Drawer title={kindLabel(a.kind)} onClose={onClose}>
      <div className="grid gap-4">
        <div className="flex items-center justify-between gap-3">
          <StatusPill tone={TONE[a.status]}>{m.activity.status[a.status]}</StatusPill>
          <span className="num text-fg-2">{formatTime(a.time_ms)}</span>
        </div>
        {a.error && (
          <Notice tone="bad">
            <span className="selectable">{pickText(a.error, a.error_en)}</span>
          </Notice>
        )}
        {a.status === "unknown" && <Notice tone="warn">{m.activity.unknownNote}</Notice>}
      </div>
      <Fields>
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
        <button type="button" className="btn w-fit" onClick={() => explore(`/tx/${a.txid}`)}>
          <ExternalLink size={17} />
          {m.common.viewInExplorer}
        </button>
      )}
    </Drawer>
  );
}
