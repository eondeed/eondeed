import { formatAmount, formatInt, retentionLabel, STATUS_LABEL } from "@eondeed/sdk";
import { CopyButton, EmptyState, Panel, Skeleton, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownLeft, ArrowUpRight, FilePlus2 } from "lucide-react";
import { Link } from "react-router";
import { ActivityList } from "../activity";
import { Notice } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

export function OverviewPage() {
  const me = useActive();
  const { t, hidden, head } = useWallet();
  const { openModal, openDrawer } = useOverlay();
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const assets = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  const activity = useQuery({ queryKey: ["activity", me.name], queryFn: () => t.call("activity.list", { account: me.name, limit: 6 }) });
  const now = head?.status?.time_ms ?? Date.now();

  const [whole, frac] = acct.data ? formatAmount(acct.data.balance).split(".") : ["", ""];
  const held = assets.data?.held.filter((a) => a.status === "active") ?? [];
  const dual = held.filter((a) => a.tier === "dual").length;
  const unregistered = acct.data && !acct.data.registered;

  return (
    <div className="grid gap-5">
      {unregistered && (
        <Notice tone="warn">
          <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
            <span>这个账户还没有登记公钥。登记之后才能发交易、接收仓单。{acct.data?.balance === "0" && "登记要付手续费，先让别人转一点 RWC 过来。"}</span>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => openModal({ kind: "register" })}>
              登记公钥
            </button>
          </div>
        </Notice>
      )}

      <div className="grid gap-5 lg:grid-cols-[3fr_2fr]">
        <Panel>
          <p className="text-fg-2">可用余额</p>
          {acct.data ? (
            <p className="num mt-1 flex items-baseline gap-2 text-5xl font-semibold tracking-tight">
              {hidden ? (
                "••••••"
              ) : (
                <span>
                  {whole}
                  {frac && <span className="text-3xl text-fg-2">.{frac}</span>}
                </span>
              )}
              <span className="text-xl font-normal text-fg-2">RWC</span>
            </p>
          ) : acct.isError ? (
            <p className="mt-2 text-fg-2">读不到余额，节点可能连不上。</p>
          ) : (
            <Skeleton className="mt-2 h-12 w-64" />
          )}
          <p className="mt-3 flex items-center gap-1.5 text-sm text-fg-2">
            <span className="font-mono text-[0.86em]">
              {me.address.slice(0, 12)}…{me.address.slice(-10)}
            </span>
            <CopyButton value={me.address} label="复制地址" />
            {acct.data?.registered && <span className="ml-3">已发出 {formatInt(acct.data.nonce)} 笔交易</span>}
          </p>
          <div className="mt-6 flex flex-wrap gap-2.5">
            <button type="button" className="btn btn-primary" disabled={!acct.data?.registered} onClick={() => openModal({ kind: "send" })}>
              <ArrowUpRight size={16} />
              发送
            </button>
            <button type="button" className="btn" onClick={() => openModal({ kind: "receive" })}>
              <ArrowDownLeft size={16} />
              接收
            </button>
            <button type="button" className="btn" disabled={!acct.data?.registered} onClick={() => openModal({ kind: "issue" })}>
              <FilePlus2 size={16} />
              签发仓单
            </button>
          </div>
        </Panel>

        <Panel
          title="名下的仓单"
          flush
          aside={
            held.length > 0 ? (
              <span>
                {formatInt(held.length)} 张{dual > 0 && `，其中 ${dual} 张双签`}
              </span>
            ) : undefined
          }
        >
          {!assets.data ? (
            <div className="p-5">
              <Skeleton className="h-24" />
            </div>
          ) : held.length === 0 ? (
            <EmptyState title="名下没有有效的仓单" hint="别人转让给你，或者你签给自己的仓单会出现在这里。" />
          ) : (
            <>
              <ul className="divide-y divide-line">
                {held.slice(0, 3).map((a) => (
                  <li key={a.id}>
                    <button type="button" onClick={() => openDrawer({ kind: "asset", id: a.id })} className="flex w-full items-center gap-3 px-5 py-3 text-left hover:bg-line/50">
                      <TierBadge tier={a.tier} />
                      <span className="min-w-0 flex-1">
                        <span className="num">存证 {retentionLabel(a.retention_days)}</span>
                        <span className="ml-3 font-mono text-[0.8rem] text-fg-3">
                          {a.id.slice(0, 8)}…{a.id.slice(-6)}
                        </span>
                      </span>
                      <StatusPill tone="ok">{STATUS_LABEL[a.status]}</StatusPill>
                    </button>
                  </li>
                ))}
              </ul>
              {held.length > 3 && (
                <p className="border-t border-line px-5 py-2.5 text-sm">
                  <Link to="/assets" className="link text-fg-2">
                    全部 {formatInt(held.length)} 张仓单
                  </Link>
                </p>
              )}
            </>
          )}
        </Panel>
      </div>

      <Panel
        title="最近活动"
        flush
        aside={
          <Link to="/accounts" className="link">
            全部活动
          </Link>
        }
      >
        {activity.data ? <ActivityList items={activity.data} now={now} /> : <div className="p-5"><Skeleton className="h-32" /></div>}
      </Panel>
    </div>
  );
}
