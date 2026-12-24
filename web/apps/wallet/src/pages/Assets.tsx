import { retentionLabel, statusLabel } from "@eondeed/sdk";
import { cx, EmptyState, ErrorState, Segmented, Skeleton, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { FilePlus2 } from "lucide-react";
import { useState } from "react";
import { useM } from "../i18n";
import { errorText, Notice, PageHead, Who } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { WalletAsset } from "../types";

type Tab = "held" | "issued";

export function AssetsPage() {
  const m = useM();
  const me = useActive();
  const { t } = useWallet();
  const { openModal, openDrawer } = useOverlay();
  const [tab, setTab] = useState<Tab>("held");
  const q = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  // 有效的排前面，已核销的放最后。
  const list = [...(q.data?.[tab] ?? [])].sort((a, b) => Number(a.status !== "active") - Number(b.status !== "active"));

  return (
    <div className="grid gap-5">
      <PageHead title={m.assets.title}>
        <button type="button" className="btn btn-primary" onClick={() => openModal({ kind: "issue" })}>
          <FilePlus2 size={16} />
          {m.assets.issue}
        </button>
      </PageHead>
      <div className="-mt-3">
        <Segmented
          label={m.assets.scope}
          value={tab}
          onChange={setTab}
          options={(["held", "issued"] as const).map((v) => ({ value: v, label: q.data ? `${m.assets[v]} ${q.data[v].length}` : m.assets[v] }))}
        />
      </div>
      {q.data?.truncated && <Notice tone="warn">{m.assets.truncated}</Notice>}
      {q.isError ? (
        <ErrorState title={m.assets.loadError} detail={errorText(q.error)} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(18.5rem,1fr))] gap-4">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-40 rounded-panel" />
          ))}
        </div>
      ) : list.length === 0 ? (
        <div className="card">
          <EmptyState title={tab === "held" ? m.assets.noHeld : m.assets.noIssued} />
        </div>
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(18.5rem,1fr))] gap-4">
          {list.map((a) => (
            <li key={a.id}>
              <AssetCard a={a} tab={tab} onOpen={() => openDrawer({ kind: "asset", id: a.id })} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** 一张仓单。存证期限是它最要紧的属性，所以字最大：期限决定了签名等级。 */
function AssetCard({ a, tab, onOpen }: { a: WalletAsset; tab: Tab; onOpen: () => void }) {
  const m = useM();
  const redeemed = a.status === "redeemed";
  return (
    <button
      type="button"
      onClick={onOpen}
      className={cx(
        "card block w-full p-5 text-left transition-colors hover:bg-raised",
        redeemed && "opacity-65",
      )}
    >
      <span className="flex items-center justify-between gap-3">
        <TierBadge tier={a.tier} />
        <StatusPill tone={redeemed ? "off" : "ok"}>{statusLabel(a.status)}</StatusPill>
      </span>
      <span className="mt-5 block">
        <span className="text-sm text-fg-2">{m.assets.retention}</span>
        <span className="num mt-0.5 block text-2xl font-semibold tracking-tight">
          {retentionLabel(a.retention_days)}
          {a.retention_days % 365 === 0 && <span className="ml-2 text-sm font-normal text-fg-3">{m.common.days(a.retention_days)}</span>}
        </span>
      </span>
      <span className="mt-5 flex items-center justify-between gap-3 border-t border-line pt-3.5 text-sm">
        <span className="flex min-w-0 items-center gap-2 text-fg-2">
          <span className="shrink-0">{tab === "held" ? m.assets.issuer : m.assets.holder}</span>
          <Who address={tab === "held" ? a.issuer : a.holder} brief className="min-w-0 text-fg" />
        </span>
        <span className="shrink-0 font-mono text-[0.8rem] text-fg-3">{a.id.slice(0, 8)}</span>
      </span>
    </button>
  );
}
