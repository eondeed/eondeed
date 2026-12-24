import { formatBytes, formatInt } from "@eondeed/sdk";
import { cx, Field, Fields, HashText, Identicon, Panel, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Lock, LockOpen, Plus } from "lucide-react";
import { useState } from "react";
import { ActivityList } from "../activity";
import { errorText, Money } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { KeyEntry } from "../types";

export function AccountsPage() {
  const me = useActive();
  const { accounts } = useWallet();
  const { openModal } = useOverlay();
  const [picked, setPicked] = useState(me.name);
  const current = accounts.find((a) => a.name === picked) ?? me;

  return (
    <div className="grid items-start gap-5 lg:grid-cols-[18rem_1fr]">
      <div className="grid gap-3">
        <ul className="grid gap-1.5">
          {accounts.map((a) => (
            <li key={a.name}>
              <button
                type="button"
                onClick={() => setPicked(a.name)}
                aria-current={a.name === current.name}
                className={cx(
                  "flex w-full items-center gap-3 rounded-control border px-3.5 py-3 text-left",
                  a.name === current.name ? "border-line-strong bg-surface shadow-panel" : "border-transparent hover:bg-line/50",
                )}
              >
                <Identicon value={a.address} size={28} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-2">
                    <span className="truncate font-medium">{a.name}</span>
                    {a.name === me.name && <span className="shrink-0 rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">当前</span>}
                  </span>
                  <span className="block font-mono text-[0.8rem] text-fg-3">
                    {a.address.slice(0, 8)}…{a.address.slice(-6)}
                  </span>
                </span>
                {a.unlocked ? <LockOpen size={15} className="shrink-0 text-fg-3" aria-label="已解锁" /> : <Lock size={15} className="shrink-0 text-fg-3" aria-label="已上锁" />}
              </button>
            </li>
          ))}
        </ul>
        <button type="button" className="btn w-full" onClick={() => openModal({ kind: "create" })}>
          <Plus size={15} />
          新建账户
        </button>
      </div>
      <AccountDetail key={current.name} a={current} isActive={current.name === me.name} />
    </div>
  );
}

function AccountDetail({ a, isActive }: { a: KeyEntry; isActive: boolean }) {
  const { t, head, setActive, refreshAccounts, toast } = useWallet();
  const { openModal } = useOverlay();
  const acct = useQuery({ queryKey: ["account", a.address], queryFn: () => t.call("account.get", { account: a.address }) });
  const keys = useQuery({ queryKey: ["keys.show", a.name], queryFn: () => t.call("keys.show", { name: a.name }), staleTime: Infinity });
  const activity = useQuery({ queryKey: ["activity", a.name, "all"], queryFn: () => t.call("activity.list", { account: a.name, limit: 100 }) });
  const now = head?.status?.time_ms ?? Date.now();

  async function exportKey() {
    const dest = await t.pickSavePath(`${a.name}.key.json`);
    if (!dest) return;
    try {
      const r = await t.call("keys.export", { name: a.name, dest });
      toast("ok", `密钥文件已另存到 ${r.file}。它是加密的，打开仍然需要口令。`);
    } catch (e) {
      toast("bad", errorText(e));
    }
  }

  async function lock() {
    await t.call("session.lock", { name: a.name });
    await refreshAccounts();
  }

  return (
    <div className="grid gap-5">
      <Panel
        flush
        title={a.name}
        aside={
          <>
            {!a.unlocked ? (
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openModal({ kind: "unlock", name: a.name })}>
                解锁并切换
              </button>
            ) : !isActive ? (
              <button type="button" className="btn btn-sm btn-primary" onClick={() => setActive(a.name)}>
                切换到这个账户
              </button>
            ) : null}
            {a.unlocked && (
              <button type="button" className="btn btn-sm" onClick={() => void lock()}>
                上锁
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={() => void exportKey()}>
              另存密钥文件
            </button>
          </>
        }
      >
        <Fields>
          <Field label="地址">
            <HashText value={a.address} full className="text-fg" />
          </Field>
          <Field label="余额">{acct.data ? <Money value={acct.data.balance} className="text-lg font-medium" /> : <Skeleton className="h-6 w-32" />}</Field>
          <Field label="公钥登记">
            {acct.data ? (
              acct.data.registered ? (
                <span className="inline-flex flex-wrap items-center gap-x-4">
                  <StatusPill tone="ok">已登记</StatusPill>
                  <span className="text-sm text-fg-2">已发出 {formatInt(acct.data.nonce)} 笔交易</span>
                </span>
              ) : (
                <span className="inline-flex flex-wrap items-center gap-x-4 gap-y-1">
                  <StatusPill tone="warn">未登记</StatusPill>
                  {isActive && (
                    <button type="button" className="link text-sm" onClick={() => openModal({ kind: "register" })}>
                      现在登记
                    </button>
                  )}
                </span>
              )
            ) : (
              <Skeleton className="h-5 w-24" />
            )}
          </Field>
          <Field label="三把公钥">
            {keys.data ? (
              <ul className="grid gap-1 text-sm">
                {[
                  { dot: "bg-mldsa", name: "ML-DSA-44", bytes: keys.data.mldsa44_bytes, use: "签每一笔交易" },
                  { dot: "bg-slhdsa", name: "SLH-DSA-128s", bytes: keys.data.slhdsa_sha2_128s_bytes, use: "给长期仓单加签" },
                  { dot: "bg-fg-3", name: "ML-KEM-768", bytes: keys.data.mlkem768_bytes, use: "接收加密的仓单资料" },
                ].map((k) => (
                  <li key={k.name} className="flex items-baseline gap-2.5">
                    <span aria-hidden className={cx("size-2 shrink-0 rounded-full", k.dot)} />
                    <span className="w-28 shrink-0">{k.name}</span>
                    <span className="num w-16 shrink-0 text-fg-2">{formatBytes(k.bytes)}</span>
                    <span className="text-fg-3">{k.use}</span>
                  </li>
                ))}
              </ul>
            ) : (
              <Skeleton className="h-16 w-72" />
            )}
          </Field>
          <Field label="密钥文件">
            <span className="selectable font-mono text-[0.8rem] break-all text-fg-2">{keys.data?.file ?? "…"}</span>
          </Field>
        </Fields>
      </Panel>
      <Panel title="活动" flush>
        {activity.data ? <ActivityList items={activity.data} now={now} empty="这个账户还没有提交过交易" /> : <div className="p-5"><Skeleton className="h-24" /></div>}
      </Panel>
    </div>
  );
}
