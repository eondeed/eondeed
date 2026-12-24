// 活动：本钱包提交过的交易。
import { formatBytes, formatInt, formatTime, timeAgo, TX_TYPE_LABEL, type TxType } from "@eondeed/sdk";
import { cx, EmptyState, Field, Fields, HashText, SigAlgList, SizeBar, StatusPill, TierBadge, type Tone } from "@eondeed/ui";
import { ArrowRightLeft, ArrowUpRight, CircleCheckBig, ExternalLink, FilePlus2, KeyRound } from "lucide-react";
import type { ComponentType } from "react";
import { Drawer, Money, Notice, Who } from "./kit";
import { useExplorer, useOverlay } from "./overlay";
import type { Activity, ActivityStatus, TxKind } from "./types";

const KIND: Record<TxKind, { icon: ComponentType<{ size?: number }>; verb: string }> = {
  register: { icon: KeyRound, verb: "登记公钥" },
  pay: { icon: ArrowUpRight, verb: "发送给" },
  issue: { icon: FilePlus2, verb: "签发仓单给" },
  transfer: { icon: ArrowRightLeft, verb: "转让仓单给" },
  redeem: { icon: CircleCheckBig, verb: "核销仓单" },
};

const STATUS: Record<ActivityStatus, { tone: Tone; label: string }> = {
  pending: { tone: "warn", label: "等待确认" },
  confirmed: { tone: "ok", label: "已确认" },
  rejected: { tone: "bad", label: "被拒绝" },
  unknown: { tone: "off", label: "结果未知" },
};

export function ActivityList({ items, now, empty }: { items: Activity[]; now: number; empty?: string }) {
  const { openDrawer } = useOverlay();
  if (items.length === 0) {
    return <EmptyState title={empty ?? "还没有活动"} hint="这里列出本钱包提交过的交易。别人转给你的，到区块浏览器里看。" />;
  }
  return (
    <ul className="divide-y divide-line">
      {items.map((a) => {
        const k = KIND[a.kind];
        const st = STATUS[a.status];
        return (
          <li key={a.txid}>
            <button
              type="button"
              onClick={() => openDrawer({ kind: "activity", item: a })}
              className="flex w-full items-center gap-3.5 px-5 py-3 text-left hover:bg-line/50"
            >
              <span className={cx("grid size-9 shrink-0 place-items-center rounded-full border border-line bg-sunken", a.status === "rejected" ? "text-bad" : "text-fg-2")}>
                <k.icon size={16} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="shrink-0">{k.verb}</span>
                  {a.to && <Who address={a.to} className="min-w-0" />}
                </span>
                <span className="mt-0.5 flex items-center gap-3 text-sm text-fg-3">
                  <span title={formatTime(a.time_ms)}>{timeAgo(a.time_ms, now)}</span>
                  {a.status !== "confirmed" && <StatusPill tone={st.tone}>{st.label}</StatusPill>}
                </span>
              </span>
              <span className="shrink-0 text-right">
                {a.amount ? <Money value={a.amount} className="font-medium" /> : a.tier ? <TierBadge tier={a.tier} /> : null}
                <span className="mt-0.5 block text-sm text-fg-3">
                  手续费 <Money value={a.fee} unit={false} />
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
  const { openDrawer } = useOverlay();
  const explore = useExplorer();
  const st = STATUS[a.status];
  return (
    <Drawer title={TX_TYPE_LABEL[a.kind.toUpperCase() as TxType] ?? a.kind} onClose={onClose}>
      <div className="grid gap-4 p-6">
        <div className="flex items-center justify-between gap-3">
          <StatusPill tone={st.tone}>{st.label}</StatusPill>
          <span className="text-sm text-fg-2">{formatTime(a.time_ms)}</span>
        </div>
        {a.error && (
          <Notice tone="bad">
            <span className="selectable">{a.error}</span>
          </Notice>
        )}
        {a.status === "unknown" && <Notice tone="warn">等了两分钟还没有看到这笔交易被确认。它可能还在排队，也可能没有被节点收到。</Notice>}
      </div>
      <Fields className="border-y border-line">
        <Field label="交易 ID">
          <HashText value={a.txid} head={12} tail={10} />
        </Field>
        <Field label="账户">
          <Who address={a.sender} />
        </Field>
        {a.to && (
          <Field label={a.kind === "pay" ? "收款方" : a.kind === "issue" ? "持有人" : "受让人"}>
            <Who address={a.to} />
          </Field>
        )}
        {a.amount && (
          <Field label="金额">
            <Money value={a.amount} />
          </Field>
        )}
        {a.asset_id && (
          <Field label="仓单">
            <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
              <button type="button" className="link font-mono text-[0.86em]" onClick={() => openDrawer({ kind: "asset", id: a.asset_id as string })}>
                {a.asset_id.slice(0, 10)}…{a.asset_id.slice(-8)}
              </button>
              {a.tier && <TierBadge tier={a.tier} />}
            </span>
          </Field>
        )}
        <Field label="手续费">
          <Money value={a.fee} />
        </Field>
        <Field label="长度">
          <span className="num">{formatBytes(a.size)}</span>
          <SizeBar size={a.size} sigAlgs={a.sig_algs} max={13_200} className="mt-1.5 max-w-56" />
        </Field>
        <Field label="签名">
          <SigAlgList algs={a.sig_algs} />
        </Field>
        {a.height ? (
          <Field label="确认高度">
            <span className="num">{formatInt(a.height)}</span>
          </Field>
        ) : null}
      </Fields>
      {a.status !== "rejected" && (
        <div className="p-6">
          <button type="button" className="btn" onClick={() => explore(`/tx/${a.txid}`)}>
            <ExternalLink size={15} />
            在浏览器中查看
          </button>
        </div>
      )}
    </Drawer>
  );
}
