import { formatAmount, formatInt, retentionLabel } from "@eondeed/sdk";
import { CopyButton, EmptyState, Skeleton, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownLeft, ArrowUpRight, FilePlus2 } from "lucide-react";
import type { ComponentType } from "react";
import { Link } from "react-router";
import { ActivityList } from "../activity";
import { useM } from "../i18n";
import { Notice, Section } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

/** 余额下面的三个操作，图标在上、文字在下。 */
function Action({ icon: I, label, disabled, onClick }: { icon: ComponentType<{ size?: number; className?: string }>; label: string; disabled?: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      className="card grid h-21 place-items-center content-center gap-2 font-medium transition-colors hover:not-disabled:bg-raised disabled:opacity-45"
    >
      <I size={20} className="text-fg-2" />
      {label}
    </button>
  );
}

export function OverviewPage() {
  const m = useM();
  const me = useActive();
  const { t, hidden, head } = useWallet();
  const { openModal, openDrawer } = useOverlay();
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const assets = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  const activity = useQuery({ queryKey: ["activity", me.name], queryFn: () => t.call("activity.list", { account: me.name, limit: 6 }) });
  const now = head?.status?.time_ms ?? Date.now();

  const [whole, frac] = acct.data ? formatAmount(acct.data.balance).split(".") : ["", ""];
  const held = assets.data?.held.filter((a) => a.status === "active") ?? [];
  const unregistered = acct.data && !acct.data.registered;

  return (
    <div className="grid gap-9">
      <div>
        <p className="text-fg-2">{m.overview.balance}</p>
        {acct.data ? (
          <p className="num mt-1 flex items-baseline gap-2.5 text-[3.4rem] leading-tight font-semibold tracking-tight">
            {hidden ? (
              "••••••"
            ) : (
              <span>
                {whole}
                {frac && <span className="text-[2rem] text-fg-2">.{frac}</span>}
              </span>
            )}
            <span className="text-xl font-normal text-fg-2">RWC</span>
          </p>
        ) : acct.isError ? (
          <p className="mt-2 text-fg-2">{m.overview.balanceError}</p>
        ) : (
          <Skeleton className="mt-2 h-14 w-72" />
        )}
        <p className="mt-1.5 flex items-center gap-1.5 text-sm text-fg-2">
          <span className="font-mono text-[0.92em]">
            {me.address.slice(0, 10)}…{me.address.slice(-8)}
          </span>
          <CopyButton value={me.address} label={m.common.copyAddress} />
        </p>
        <div className="mt-6 grid grid-cols-3 gap-3">
          <Action icon={ArrowUpRight} label={m.nav.send} disabled={!acct.data?.registered} onClick={() => openModal({ kind: "send" })} />
          <Action icon={ArrowDownLeft} label={m.nav.receive} onClick={() => openModal({ kind: "receive" })} />
          <Action icon={FilePlus2} label={m.assets.issue} disabled={!acct.data?.registered} onClick={() => openModal({ kind: "issue" })} />
        </div>
        {unregistered && (
          <div className="mt-3">
            <Notice tone="warn">
              <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
                <span>{acct.data?.balance === "0" ? m.overview.unregisteredEmpty : m.overview.unregistered}</span>
                <button type="button" className="btn btn-sm btn-primary" onClick={() => openModal({ kind: "register" })}>
                  {m.overview.register}
                </button>
              </div>
            </Notice>
          </div>
        )}
      </div>

      <Section
        title={m.overview.assets}
        aside={
          held.length > 3 && (
            <Link to="/assets" className="link">
              {m.overview.allAssets(held.length)}
            </Link>
          )
        }
      >
        {!assets.data ? (
          <div className="p-5">
            <Skeleton className="h-24" />
          </div>
        ) : held.length === 0 ? (
          <EmptyState title={m.overview.noAssets} />
        ) : (
          <ul className="divide-y divide-line">
            {held.slice(0, 3).map((a) => (
              <li key={a.id}>
                <button type="button" onClick={() => openDrawer({ kind: "asset", id: a.id })} className="flex w-full items-center gap-4 px-5 py-3.5 text-left hover:bg-line/50">
                  <span className="min-w-0 flex-1">
                    <span className="font-mono text-[0.92em]">
                      {a.id.slice(0, 10)}…{a.id.slice(-8)}
                    </span>
                    <span className="mt-0.5 block text-sm text-fg-2">{m.overview.retention(retentionLabel(a.retention_days))}</span>
                  </span>
                  <TierBadge tier={a.tier} />
                </button>
              </li>
            ))}
          </ul>
        )}
      </Section>

      <Section
        title={m.overview.activity}
        aside={
          <Link to="/accounts" className="link">
            {m.overview.allActivity}
          </Link>
        }
      >
        {activity.data ? (
          <ActivityList items={activity.data} now={now} />
        ) : (
          <div className="p-5">
            <Skeleton className="h-32" />
          </div>
        )}
      </Section>
    </div>
  );
}
