import { formatBytes } from "@eondeed/sdk";
import { cx, Field, Fields, HashText, Identicon, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Lock, LockOpen, Plus } from "lucide-react";
import { useState } from "react";
import { ActivityList } from "../activity";
import { useM } from "../i18n";
import { errorText, Money, PageHead, Section } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { KeyEntry } from "../types";

export function AccountsPage() {
  const m = useM();
  const me = useActive();
  const { accounts } = useWallet();
  const { openModal } = useOverlay();
  const [picked, setPicked] = useState(me.name);
  const current = accounts.find((a) => a.name === picked) ?? me;

  return (
    <>
      <PageHead title={m.accounts.title}>
        <button type="button" className="btn" onClick={() => openModal({ kind: "create" })}>
          <Plus size={16} />
          {m.nav.newAccount}
        </button>
      </PageHead>
      <div className="@container">
      <div className="grid items-start gap-6 @4xl:grid-cols-[16rem_1fr]">
        <ul className="grid grid-cols-2 gap-1 @4xl:grid-cols-1">
          {accounts.map((a) => (
            <li key={a.name}>
              <button
                type="button"
                onClick={() => setPicked(a.name)}
                aria-current={a.name === current.name}
                className={cx(
                  "flex w-full items-center gap-3 rounded-control px-3.5 py-3 text-left",
                  a.name === current.name ? "bg-line" : "hover:bg-line/50",
                )}
              >
                <Identicon value={a.address} size={28} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-2">
                    <span className="truncate font-medium">{a.name}</span>
                    {a.name === me.name && <span className="shrink-0 rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">{m.nav.current}</span>}
                  </span>
                  <span className="block font-mono text-[0.8rem] text-fg-3">
                    {a.address.slice(0, 8)}…{a.address.slice(-6)}
                  </span>
                </span>
                {a.unlocked ? <LockOpen size={15} className="shrink-0 text-fg-3" aria-label={m.nav.unlocked} /> : <Lock size={15} className="shrink-0 text-fg-3" aria-label={m.nav.locked} />}
              </button>
            </li>
          ))}
        </ul>
        <AccountDetail key={current.name} a={current} isActive={current.name === me.name} />
      </div>
      </div>
    </>
  );
}

function AccountDetail({ a, isActive }: { a: KeyEntry; isActive: boolean }) {
  const m = useM();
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
      toast("ok", m.accounts.exported(r.file));
    } catch (e) {
      toast("bad", errorText(e));
    }
  }

  async function lock() {
    await t.call("session.lock", { name: a.name });
    await refreshAccounts();
  }

  return (
    <div className="grid min-w-0 gap-8">
      <Section
        title={a.name}
        aside={
          <>
            {!a.unlocked ? (
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openModal({ kind: "unlock", name: a.name })}>
                {m.accounts.unlockAndUse}
              </button>
            ) : !isActive ? (
              <button type="button" className="btn btn-sm btn-primary" onClick={() => setActive(a.name)}>
                {m.accounts.use}
              </button>
            ) : null}
            {a.unlocked && (
              <button type="button" className="btn btn-sm" onClick={() => void lock()}>
                {m.accounts.lock}
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={() => void exportKey()}>
              {m.accounts.export}
            </button>
          </>
        }
      >
        <Fields>
          <Field label={m.accounts.address}>
            <HashText value={a.address} full className="text-fg" />
          </Field>
          <Field label={m.accounts.balance}>{acct.data ? <Money value={acct.data.balance} className="text-lg font-medium" /> : <Skeleton className="h-6 w-32" />}</Field>
          <Field label={m.accounts.registration}>
            {acct.data ? (
              acct.data.registered ? (
                <span className="inline-flex flex-wrap items-center gap-x-4">
                  <StatusPill tone="ok">{m.accounts.registered}</StatusPill>
                  <span className="text-sm text-fg-2">{m.accounts.sentCount(acct.data.nonce)}</span>
                </span>
              ) : (
                <span className="inline-flex flex-wrap items-center gap-x-4 gap-y-1">
                  <StatusPill tone="warn">{m.accounts.notRegistered}</StatusPill>
                  {isActive && (
                    <button type="button" className="link text-sm" onClick={() => openModal({ kind: "register" })}>
                      {m.common.registerNow}
                    </button>
                  )}
                </span>
              )
            ) : (
              <Skeleton className="h-5 w-24" />
            )}
          </Field>
          <Field label={m.accounts.keys}>
            {keys.data ? (
              <ul className="grid gap-1 text-sm">
                {[
                  { dot: "bg-mldsa", name: "ML-DSA-44", bytes: keys.data.mldsa44_bytes, use: m.accounts.keyUse.mldsa },
                  { dot: "bg-slhdsa", name: "SLH-DSA-128s", bytes: keys.data.slhdsa_sha2_128s_bytes, use: m.accounts.keyUse.slhdsa },
                  { dot: "bg-fg-3", name: "ML-KEM-768", bytes: keys.data.mlkem768_bytes, use: m.accounts.keyUse.mlkem },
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
          <Field label={m.accounts.file}>
            <span className="selectable font-mono text-[0.8rem] break-all text-fg-2">{keys.data?.file ?? "…"}</span>
          </Field>
        </Fields>
      </Section>
      <Section title={m.accounts.activity}>
        {activity.data ? <ActivityList items={activity.data} now={now} empty={m.accounts.noActivity} /> : <div className="p-5"><Skeleton className="h-24" /></div>}
      </Section>
    </div>
  );
}
