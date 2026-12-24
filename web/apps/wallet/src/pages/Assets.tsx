import { formatInt, retentionLabel, STATUS_LABEL } from "@eondeed/sdk";
import { cx, EmptyState, ErrorState, Segmented, Skeleton, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { FilePlus2 } from "lucide-react";
import { useState } from "react";
import { errorText, Notice, Who } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { WalletAsset } from "../types";

type Tab = "held" | "issued";

export function AssetsPage() {
  const me = useActive();
  const { t } = useWallet();
  const { openModal, openDrawer } = useOverlay();
  const [tab, setTab] = useState<Tab>("held");
  const q = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  // 有效的排前面，已核销的放最后。
  const list = [...(q.data?.[tab] ?? [])].sort((a, b) => Number(a.status !== "active") - Number(b.status !== "active"));

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          label="仓单范围"
          value={tab}
          onChange={setTab}
          options={[
            { value: "held", label: `我持有的${q.data ? ` ${q.data.held.length}` : ""}` },
            { value: "issued", label: `我签发给别人的${q.data ? ` ${q.data.issued.length}` : ""}` },
          ]}
        />
        <button type="button" className="btn btn-primary" onClick={() => openModal({ kind: "issue" })}>
          <FilePlus2 size={16} />
          签发仓单
        </button>
      </div>
      {q.data?.truncated && <Notice tone="warn">这个账户名下的仓单太多，节点只返回了前面一部分。</Notice>}
      {q.isError ? (
        <ErrorState title="读不到仓单" detail={errorText(q.error)} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-40 rounded-panel" />
          ))}
        </div>
      ) : list.length === 0 ? (
        <div className="rounded-panel border border-line bg-surface">
          <EmptyState
            title={tab === "held" ? "名下没有仓单" : "还没有签给别人的仓单"}
            hint={tab === "held" ? "别人转让给你，或者你签给自己的仓单会出现在这里。" : "这里只列出用本钱包签发的仓单。"}
          />
        </div>
      ) : (
        <ul className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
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
  const redeemed = a.status === "redeemed";
  return (
    <button
      type="button"
      onClick={onOpen}
      className={cx(
        "block w-full rounded-panel border border-line bg-surface p-5 text-left shadow-panel transition-colors hover:border-line-strong",
        redeemed && "opacity-65",
      )}
    >
      <span className="flex items-center justify-between gap-3">
        <TierBadge tier={a.tier} />
        <StatusPill tone={redeemed ? "off" : "ok"}>{STATUS_LABEL[a.status]}</StatusPill>
      </span>
      <span className="mt-5 block">
        <span className="text-sm text-fg-2">存证期限</span>
        <span className="num mt-0.5 block text-2xl font-semibold tracking-tight">
          {retentionLabel(a.retention_days)}
          {a.retention_days % 365 === 0 && <span className="ml-2 text-sm font-normal text-fg-3">{formatInt(a.retention_days)} 天</span>}
        </span>
      </span>
      <span className="mt-5 flex items-center justify-between gap-3 border-t border-line pt-3.5 text-sm">
        <span className="flex min-w-0 items-center gap-2 text-fg-2">
          <span className="shrink-0">{tab === "held" ? "发行人" : "持有人"}</span>
          <Who address={tab === "held" ? a.issuer : a.holder} className="min-w-0 text-fg" />
        </span>
        <span className="shrink-0 font-mono text-[0.8rem] text-fg-3">{a.id.slice(0, 8)}</span>
      </span>
    </button>
  );
}
