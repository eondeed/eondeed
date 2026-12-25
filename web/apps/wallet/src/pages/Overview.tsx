import { formatAmount, retentionLabel, sigAlg } from "@eondeed/sdk";
import { CopyButton, Skeleton, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownLeft, ArrowUpRight, FilePlus2 } from "lucide-react";
import type { CSSProperties } from "react";
import { Link, useNavigate } from "react-router";
import { ActivityList } from "../activity";
import { useM } from "../i18n";
import { Empty, ListSkeleton, Notice, Section } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { WalletAsset } from "../types";

/** 余额，全页最大的字。小数和单位小一档。 */
function Balance({ value }: { value: string }) {
  const { hidden } = useWallet();
  const [whole = "", frac] = formatAmount(value).split(".");
  const small = `${hidden || !frac ? "" : `.${frac}`} RWC`;
  // 折合成多少个大字的宽度，样式照它定字号，再长的数也在一行里。小字是大字的 0.42 倍。
  const chars = Math.max(hidden ? 6 : whole.length, 5) + small.length * 0.42;
  return (
    <p className="num heading hero-amount" style={{ "--chars": chars } as CSSProperties}>
      {hidden ? "••••••" : whole}
      <small>{small}</small>
    </p>
  );
}

export function OverviewPage() {
  const m = useM();
  const me = useActive();
  const { t, head } = useWallet();
  const { openModal, openDrawer } = useOverlay();
  const navigate = useNavigate();
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const assets = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  const activity = useQuery({ queryKey: ["activity", me.name], queryFn: () => t.call("activity.list", { account: me.name, limit: 6 }) });
  const now = head?.status?.time_ms ?? Date.now();

  const held = assets.data?.held.filter((a) => a.status === "active") ?? [];
  const registered = !!acct.data?.registered;

  return (
    <>
      <section className="hero">
        <h1 className="sr-only">{m.nav.overview}</h1>
        <p className="text-fg-2">{m.overview.balance}</p>
        {acct.data ? <Balance value={acct.data.balance} /> : acct.isError ? <p className="heading t-2 my-4">{m.overview.balanceError}</p> : <Skeleton className="my-4 h-16 w-72" />}
        <p className="flex items-center gap-1.5 text-fg-2">
          <span className="font-mono text-[0.92em]">
            {me.address.slice(0, 10)}…{me.address.slice(-8)}
          </span>
          <CopyButton value={me.address} label={m.common.copyAddress} />
        </p>
        <div className="mt-7 flex flex-wrap gap-3">
          <button type="button" className="btn btn-primary btn-lg" disabled={!registered} onClick={() => openModal({ kind: "send" })}>
            <ArrowUpRight size={20} />
            {m.nav.send}
          </button>
          <button type="button" className="btn btn-lg" onClick={() => openModal({ kind: "receive" })}>
            <ArrowDownLeft size={20} />
            {m.nav.receive}
          </button>
          <button type="button" className="btn btn-lg" disabled={!registered} onClick={() => void navigate("/issue")}>
            <FilePlus2 size={20} />
            {m.assets.issue}
          </button>
        </div>
        {acct.data && !registered && (
          <div className="mt-6">
            <Notice
              tone="warn"
              action={
                <button type="button" className="btn btn-sm btn-primary" onClick={() => openModal({ kind: "register" })}>
                  {m.overview.register}
                </button>
              }
            >
              {acct.data.balance === "0" ? m.overview.unregisteredEmpty : m.overview.unregistered}
            </Notice>
          </div>
        )}
      </section>

      <Section
        band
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
          <ListSkeleton />
        ) : held.length === 0 ? (
          <Empty title={m.overview.noAssets} />
        ) : (
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(17rem,1fr))] gap-3">
            {held.slice(0, 3).map((a) => (
              <li key={a.id}>
                <ReceiptTile a={a} onOpen={() => openDrawer({ kind: "asset", id: a.id })} />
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
        {activity.data ? <ActivityList items={activity.data} now={now} /> : <ListSkeleton />}
      </Section>
    </>
  );
}

const FILL: Record<string, string> = { "ML-DSA-44": "bg-mldsa", "SLH-DSA-SHA2-128s": "bg-slhdsa" };
const ALL_SIGS = Object.keys(FILL).reduce((n, alg) => n + sigAlg(alg).sigBytes, 0);

/**
 * 一张仓单，和官网、浏览器首屏的区块同一种画法。存证期限是它最要紧的属性，字最大：期限决定了签名等级。
 * 底边是每笔交易要带的签名，按字节画，双签填满一整条。
 */
function ReceiptTile({ a, onOpen }: { a: WalletAsset; onOpen: () => void }) {
  const m = useM();
  return (
    <button type="button" onClick={onOpen} className="tile receipt-tile">
      <span className="flex items-start justify-between gap-3">
        <span>
          <span className="num heading t-2 block">{retentionLabel(a.retention_days)}</span>
          <span className="mt-1 block text-fg-2">{m.assets.retention}</span>
        </span>
        <TierBadge tier={a.tier} />
      </span>
      <span className="font-mono text-[0.86em] text-fg-2">
        {a.id.slice(0, 10)}…{a.id.slice(-8)}
      </span>
      <span aria-hidden className="receipt-tile-bytes">
        {a.required_sigs.map((alg) => (
          <span key={alg} className={FILL[alg] ?? "bg-fg-3"} style={{ width: `${(sigAlg(alg).sigBytes / ALL_SIGS) * 100}%` }} />
        ))}
      </span>
    </button>
  );
}
