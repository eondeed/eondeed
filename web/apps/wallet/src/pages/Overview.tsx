import { formatAmount, retentionLabel, shortHash, sigAlg } from "@eondeed/sdk";
import { CopyButton, Identicon, Skeleton, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownLeft, ArrowRight, ArrowUpRight, ChevronRight, FilePlus2 } from "lucide-react";
import type { CSSProperties } from "react";
import { Link, useNavigate } from "react-router";
import { ActivityList } from "../activity";
import { useM } from "../i18n";
import { Empty, Failed, ListSkeleton, Notice, Section, Who } from "../kit";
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
      <section className="hero overview">
        <h1 className="sr-only">{m.nav.overview}</h1>
        <div className="overview-head">
          <div className="overview-funds">
            <p className="text-fg-2">{m.overview.balance}</p>
            {acct.data ? (
              <Balance value={acct.data.balance} />
            ) : acct.isError ? (
              <Failed title={m.overview.balanceError} error={acct.error} onRetry={() => void acct.refetch()} />
            ) : (
              <Skeleton className="my-4 h-16 w-64" />
            )}
            <p className="flex items-center gap-2">
              <Identicon value={me.address} size={22} />
              <Link to="/accounts" title={me.name} className="truncate font-medium hover:underline">{me.name}</Link>
              <span className="shrink-0 font-mono text-[0.86em] text-fg-2" title={me.address}>{shortHash(me.address, 8, 6)}</span>
              <CopyButton value={me.address} label={m.common.copyAddress} />
            </p>
          </div>
          <div className="overview-actions">
            <button type="button" className="btn btn-primary" disabled={!registered} onClick={() => openModal({ kind: "send" })}>
              <ArrowUpRight size={24} />
              {m.nav.send}
            </button>
            <button type="button" className="btn" onClick={() => openModal({ kind: "receive" })}>
              <ArrowDownLeft size={24} />
              {m.nav.receive}
            </button>
            <button type="button" className="btn" disabled={!registered} onClick={() => void navigate("/issue")}>
              <FilePlus2 size={22} />
              {m.assets.issue}
            </button>
          </div>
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
          assets.data && (
            <Link to="/assets" className="link inline-flex items-center gap-2">
              {m.overview.allAssets(assets.data.held.length)}
              <ArrowRight aria-hidden size={16} />
            </Link>
          )
        }
      >
        {assets.isError ? (
          <Failed title={m.assets.loadError} error={assets.error} onRetry={() => void assets.refetch()} />
        ) : !assets.data ? (
          <ListSkeleton />
        ) : held.length === 0 ? (
          <Empty title={m.overview.noAssets} />
        ) : (
          <ul className="grid gap-2">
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
          <Link to="/accounts#activity" className="link inline-flex items-center gap-2">
            {m.overview.allActivity}
            <ArrowRight aria-hidden size={16} />
          </Link>
        }
      >
        {activity.isError ? (
          <Failed title={m.accounts.activityError} error={activity.error} onRetry={() => void activity.refetch()} />
        ) : activity.data ? <ActivityList items={activity.data} now={now} /> : <ListSkeleton />}
      </Section>
    </>
  );
}

const FILL: Record<string, string> = { "ML-DSA-44": "bg-mldsa", "SLH-DSA-SHA2-128s": "bg-slhdsa" };
const ALL_SIGS = Object.keys(FILL).reduce((n, alg) => n + sigAlg(alg).sigBytes, 0);

/**
 * 一行一张仓单。期限决定签名等级，下面的线段按签名字节数画，双签填满一整条。
 */
function ReceiptTile({ a, onOpen }: { a: WalletAsset; onOpen: () => void }) {
  const m = useM();
  return (
    <button type="button" onClick={onOpen} className="tile receipt-tile">
      <span>
        <span className="block text-sm text-fg-2">{m.assets.retention}</span>
        <span className="num heading t-3">{retentionLabel(a.retention_days)}</span>
      </span>
      <span>
        <span className="block text-sm text-fg-2">{m.asset.id}</span>
        <span className="font-mono text-[0.86em]" title={a.id}>{shortHash(a.id, 10, 8)}</span>
      </span>
      <span className="min-w-0">
        <span className="block text-sm text-fg-2">{m.assets.issuer}</span>
        <Who address={a.issuer} brief className="max-w-full align-middle" />
      </span>
      <span className="grid justify-items-start gap-2">
        <TierBadge tier={a.tier} />
        <span aria-hidden className="flex h-1.5 w-full overflow-hidden rounded-full bg-line-strong">
          {a.required_sigs.map((alg) => (
            <span key={alg} className={FILL[alg] ?? "bg-fg-3"} style={{ width: `${(sigAlg(alg).sigBytes / ALL_SIGS) * 100}%` }} />
          ))}
        </span>
      </span>
      <ChevronRight aria-hidden className="text-fg-2" size={18} />
    </button>
  );
}
