import { formatBytes } from "@eondeed/sdk";
import { cx, HashText, Identicon, Skeleton, StatusPill } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Lock, LockOpen, Plus } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";
import { ActivityList } from "../activity";
import { useM } from "../i18n";
import { errorText, Failed, Field, Fields, ListSkeleton, Money, PageHead, Section } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { KeyEntry } from "../types";

export function AccountsPage() {
  // 侧栏切换当前账户后，详情和活动也应切换过去。
  return <AccountBrowser key={useActive().name} />;
}

function AccountBrowser() {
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
          <Plus size={18} />
          {m.nav.newAccount}
        </button>
      </PageHead>
      <section className="section">
        <ul className="account-list grid grid-cols-[repeat(auto-fill,minmax(16.5rem,1fr))] gap-3">
          {accounts.map((a) => (
            <li key={a.name}>
              <button type="button" title={a.name} onClick={() => setPicked(a.name)} aria-current={a.name === current.name} className="tile flex w-full items-center gap-3">
                <Identicon value={a.address} size={32} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5">
                    <span className="truncate font-semibold">{a.name}</span>
                    {a.name === me.name && <span className="shrink-0 rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">{m.nav.current}</span>}
                  </span>
                  <span className="block font-mono text-[0.86em] text-fg-2">
                    {a.address.slice(0, 8)}…{a.address.slice(-6)}
                  </span>
                </span>
                {a.unlocked ? <LockOpen size={17} className="shrink-0 text-fg-2" aria-label={m.nav.unlocked} /> : <Lock size={17} className="shrink-0 text-fg-2" aria-label={m.nav.locked} />}
              </button>
            </li>
          ))}
        </ul>
      </section>
      <AccountDetail key={current.name} a={current} isActive={current.name === me.name} />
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
  const [pending, setPending] = useState(false);
  const { hash } = useLocation();
  const activitySection = useRef<HTMLDivElement>(null);
  // 从总览的“全部活动”进来时，等上面的字段有了实际高度再定位。
  const loading = acct.isPending || keys.isPending || activity.isPending;
  useEffect(() => {
    const section = activitySection.current;
    const main = section?.closest("main");
    if (hash !== "#activity" || loading || !isActive || !section || !main) return;
    section.focus({ preventScroll: true });
    // 只动内容栏。scrollIntoView 在矮窗口会连同标题栏和侧栏一起滚走。
    main.scrollTop += section.getBoundingClientRect().top - main.getBoundingClientRect().top;
  }, [hash, loading, isActive]);

  async function exportKey() {
    setPending(true);
    try {
      const dest = await t.pickSavePath(`${a.name}.key.json`);
      if (!dest) return;
      const r = await t.call("keys.export", { name: a.name, dest });
      toast("ok", m.accounts.exported(r.file));
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setPending(false);
    }
  }

  async function lock() {
    setPending(true);
    try {
      await t.call("session.lock", { name: a.name });
      await refreshAccounts();
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setPending(false);
    }
  }

  return (
    <>
      <Section
        band
        title={a.name}
        aside={
          <fieldset className="flex flex-wrap gap-2" disabled={pending}>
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
          </fieldset>
        }
      >
        <Fields className="account-fields">
          <Field label={m.accounts.address}>
            <HashText value={a.address} full className="text-fg" />
          </Field>
          <Field label={m.accounts.balance}>
            {acct.data ? <Money value={acct.data.balance} className="heading t-3" /> : acct.isError ? (
              <Failed title={m.overview.balanceError} error={acct.error} onRetry={() => void acct.refetch()} />
            ) : <Skeleton className="h-6 w-32" />}
          </Field>
          {(!acct.isError || acct.data) && <Field label={m.accounts.registration}>
            {acct.data ? (
              acct.data.registered ? (
                <span className="inline-flex flex-wrap items-center gap-x-4">
                  <StatusPill tone="ok">{m.accounts.registered}</StatusPill>
                  <span className="text-fg-2">{m.accounts.sentCount(acct.data.nonce)}</span>
                </span>
              ) : (
                <span className="inline-flex flex-wrap items-center gap-x-4 gap-y-1">
                  <StatusPill tone="warn">{m.accounts.notRegistered}</StatusPill>
                  {isActive && (
                    <button type="button" className="link" onClick={() => openModal({ kind: "register" })}>
                      {m.common.registerNow}
                    </button>
                  )}
                </span>
              )
            ) : (
              <Skeleton className="h-5 w-24" />
            )}
          </Field>}
          <Field label={m.accounts.keys}>
            {keys.data ? (
              <ul className="grid gap-1.5">
                {[
                  { dot: "bg-mldsa", name: "ML-DSA-44", bytes: keys.data.mldsa44_bytes, use: m.accounts.keyUse.mldsa },
                  { dot: "bg-slhdsa", name: "SLH-DSA-128s", bytes: keys.data.slhdsa_sha2_128s_bytes, use: m.accounts.keyUse.slhdsa },
                  { dot: "bg-fg-3", name: "ML-KEM-768", bytes: keys.data.mlkem768_bytes, use: m.accounts.keyUse.mlkem },
                ].map((k) => (
                  <li key={k.name} className="flex items-baseline gap-2.5">
                    <span aria-hidden className={cx("size-2 shrink-0 rounded-full", k.dot)} />
                    <span className="w-32 shrink-0">{k.name}</span>
                    <span className="num w-20 shrink-0 text-fg-2">{formatBytes(k.bytes)}</span>
                    <span className="text-fg-2">{k.use}</span>
                  </li>
                ))}
              </ul>
            ) : keys.isError ? (
              <Failed title={m.accounts.keysError} error={keys.error} onRetry={() => void keys.refetch()} />
            ) : (
              <Skeleton className="h-16 w-72" />
            )}
          </Field>
          {keys.data && (
            <Field label={m.accounts.file}>
              <span className="selectable font-mono text-[0.86em] break-all">{keys.data.file}</span>
            </Field>
          )}
        </Fields>
      </Section>
      <div id="activity" ref={activitySection} tabIndex={-1} className="outline-none">
        <Section title={m.accounts.activity}>
          {activity.isError ? (
            <Failed title={m.accounts.activityError} error={activity.error} onRetry={() => void activity.refetch()} />
          ) : activity.data ? <ActivityList items={activity.data} now={now} empty={m.accounts.noActivity} /> : <ListSkeleton />}
        </Section>
      </div>
    </>
  );
}
