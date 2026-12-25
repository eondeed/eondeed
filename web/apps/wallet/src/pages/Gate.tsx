// 进主界面之前的两道门：第一次用时新建账户，之后每次用口令解锁。
import { formatInt, shortHash } from "@eondeed/sdk";
import { cx, CopyButton, CourseIdentity, Identicon, LangSwitch, Logo, ThemeToggle } from "@eondeed/ui";
import { ArrowLeft, ArrowRight, Check, ChevronsUpDown, Eye, EyeOff, LoaderCircle, LockKeyhole, Plus } from "lucide-react";
import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useM } from "../i18n";
import { AddressBlock, errorText, FieldError, FormField, Notice } from "../kit";
import { MOCK_PASSWORD } from "../mock";
import { ReceiptStack } from "../stack";
import { useWallet } from "../store";
import type { KeyEntry } from "../types";

/** 新建账户：起名、设口令，然后备份密钥文件。 */
export function CreateAccount({
  onDone,
  onCancel,
  onCreated,
  onBusyChange,
  inModal = false,
}: {
  onDone: (name: string) => void;
  onCancel?: () => void;
  /** 账户建好、进入备份那一步时通知外面。 */
  onCreated?: () => void;
  onBusyChange?: (busy: boolean) => void;
  /** 放在弹窗里时，标题由弹窗显示，这里不再重复。 */
  inModal?: boolean;
}) {
  const m = useM();
  const { t, info, accounts, refreshAccounts, setActive } = useWallet();
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  const [pw2, setPw2] = useState("");
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [created, setCreated] = useState<KeyEntry | null>(null);
  const [backup, setBackup] = useState("");

  const nameOk = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$/.test(name);
  const taken = accounts.some((a) => a.name === name);
  const pwOk = pw.length >= info.min_password_len;
  const same = pw === pw2;
  const valid = nameOk && !taken && pwOk && same && !!pw2 && ack;

  function pending(value: boolean) {
    setBusy(value);
    onBusyChange?.(value);
  }

  async function create(e: FormEvent) {
    e.preventDefault();
    if (!valid || busy) return;
    pending(true);
    setError(null);
    try {
      const k = await t.call("keys.create", { name, password: pw });
      setPw("");
      setPw2("");
      setCreated(k);
      onCreated?.();
      await refreshAccounts();
    } catch (err) {
      setError(err);
    } finally {
      pending(false);
    }
  }

  // 在锁屏新建账户时，过早切换账户会导致整个备份步骤被卸载。
  async function finish() {
    if (!created || busy) return;
    pending(true);
    try {
      if (!accounts.some((a) => a.name === created.name)) await refreshAccounts();
      setActive(created.name);
      onDone(created.name);
    } catch (err) {
      setError(err);
    } finally {
      pending(false);
    }
  }

  async function exportKey() {
    if (!created || busy) return;
    pending(true);
    setError(null);
    try {
      const dest = await t.pickSavePath(`${created.name}.key.json`);
      if (dest) setBackup((await t.call("keys.export", { name: created.name, dest })).file);
    } catch (err) {
      setError(err);
    } finally {
      pending(false);
    }
  }

  if (created) {
    return (
      <div className="grid gap-6">
        <h2 className={cx("heading", inModal ? "t-3" : "t-1")}>{m.gate.backupTitle}</h2>
        <div>
          <p className="mb-1.5 font-semibold">{created.name}</p>
          <div className="flex items-start gap-2">
            <AddressBlock address={created.address} />
            <CopyButton value={created.address} label={m.common.copyAddress} />
          </div>
        </div>
        <Notice tone="warn">{m.gate.backupWarn}</Notice>
        {backup && (
          <Notice tone="ok">
            <span className="inline-flex items-center gap-1.5">
              <Check size={18} className="text-ok" />
              {m.gate.backupSaved}
            </span>
            <span className="selectable mt-0.5 block font-mono text-[0.86em] break-all">{backup}</span>
          </Notice>
        )}
        {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        <div className="grid gap-3">
          {backup ? (
            <button type="button" className="btn btn-primary btn-lg" disabled={busy} onClick={() => void finish()}>
              {inModal ? m.common.done : m.gate.enter}
            </button>
          ) : (
            <button type="button" className="btn btn-primary btn-lg" disabled={busy} onClick={() => void exportKey()}>
              {m.gate.backupSave}
            </button>
          )}
          <button type="button" className="btn btn-lg border-transparent text-fg-2" disabled={busy} onClick={() => void (backup ? exportKey() : finish())}>
            {backup ? m.gate.backupAgain : m.gate.backupLater}
          </button>
        </div>
      </div>
    );
  }

  const field = cx("input", !inModal && "input-lg");
  return (
    <form onSubmit={(e) => void create(e)} aria-busy={busy} inert={busy} className="grid gap-5">
      {!inModal && <h2 className="heading t-1 mb-2">{m.gate.createTitle}</h2>}
      <FormField label={m.gate.name} error={name && !nameOk ? m.gate.nameInvalid : taken ? m.gate.nameTaken : undefined}>
        <input
          value={name}
          onChange={(e) => setName(e.target.value.trim())}
          aria-invalid={!!name && (!nameOk || taken)}
          autoFocus={!inModal}
          spellCheck={false}
          autoComplete="off"
          placeholder={m.gate.namePlaceholder}
          className={field}
        />
      </FormField>
      <FormField label={m.gate.password} error={pw && !pwOk ? m.gate.passwordMin(info.min_password_len) : undefined}>
        <input type="password" value={pw} onChange={(e) => setPw(e.target.value)} aria-invalid={!!pw && !pwOk} placeholder={m.gate.passwordMin(info.min_password_len)} autoComplete="new-password" className={field} />
      </FormField>
      <FormField label={m.gate.passwordAgain} error={pw2 && !same ? m.gate.passwordMismatch : undefined}>
        <input type="password" value={pw2} onChange={(e) => setPw2(e.target.value)} aria-invalid={!!pw2 && !same} autoComplete="new-password" className={field} />
      </FormField>
      <label className="flex items-start gap-3">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="mt-[0.3em] size-4 shrink-0 accent-[var(--text)]" />
        <span>{m.gate.ack}</span>
      </label>
      {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
      <div className={inModal ? "mt-1 flex justify-end gap-3" : "mt-1 grid"}>
        {inModal && onCancel && (
          <button type="button" className="btn" onClick={onCancel}>
            {m.common.cancel}
          </button>
        )}
        <button type="submit" className={cx("btn btn-primary", !inModal && "btn-lg")} disabled={!valid || busy}>
          {busy ? m.gate.creating : m.gate.create}
        </button>
      </div>
    </form>
  );
}

/** 锁屏和切换账户时共用，账户变化会重建表单，清除口令。 */
export function UnlockForm({
  name, onDone, onBusyChange,
}: {
  name: string;
  onDone?: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const m = useM();
  const { t, refreshAccounts, setActive } = useWallet();
  const [pw, setPw] = useState("");
  const [visible, setVisible] = useState(false);
  const [caps, setCaps] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const input = useRef<HTMLInputElement>(null);
  const hintId = useId();

  async function unlock(e: FormEvent) {
    e.preventDefault();
    if (!pw || busy) return;
    setBusy(true);
    onBusyChange?.(true);
    setVisible(false);
    setError(null);
    try {
      await t.call("session.unlock", { name, password: pw });
      setPw("");
      await refreshAccounts();
      setActive(name);
      onDone?.();
    } catch (err) {
      setError(err);
      input.current?.focus();
      input.current?.select();
    } finally {
      setBusy(false);
      onBusyChange?.(false);
    }
  }

  const toggle = visible ? m.gate.hidePassword : m.gate.showPassword;
  return (
    <form onSubmit={(e) => void unlock(e)} aria-busy={busy} className="w-full">
      <div className="relative">
        <LockKeyhole aria-hidden size={18} className="pointer-events-none absolute top-1/2 left-4 -translate-y-1/2 text-fg-2" />
        <input
          ref={input}
          type={visible ? "text" : "password"}
          value={pw}
          readOnly={busy}
          onChange={(e) => {
            setPw(e.target.value);
            setError(null);
          }}
          onKeyUp={(e) => setCaps(e.getModifierState("CapsLock"))}
          onBlur={() => setCaps(false)}
          aria-label={m.gate.password}
          aria-describedby={hintId}
          aria-invalid={error !== null}
          placeholder={m.gate.password}
          autoComplete="current-password"
          spellCheck={false}
          autoCapitalize="none"
          autoCorrect="off"
          autoFocus={!onDone}
          className="input input-lg px-12"
        />
        <button
          type="button"
          disabled={busy}
          aria-label={toggle}
          title={toggle}
          className="absolute top-1/2 right-2 grid size-10 -translate-y-1/2 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => setVisible((v) => !v)}
        >
          {visible ? <EyeOff size={19} /> : <Eye size={19} />}
        </button>
      </div>
      <div id={hintId} className="gate-hint">
        {error !== null ? (
          <FieldError>{errorText(error)}</FieldError>
        ) : caps ? (
          <span role="status" className="text-warn">{m.gate.capsLock}</span>
        ) : (
          import.meta.env.VITE_MOCK === "1" && <span>{m.gate.mockPassword(MOCK_PASSWORD)}</span>
        )}
      </div>
      <button type="submit" disabled={!pw || busy} className="btn btn-primary btn-lg w-full">
        {busy ? m.gate.unlocking : m.gate.unlock}
        {busy ? <LoaderCircle size={19} aria-hidden className="animate-spin" /> : <ArrowRight size={19} aria-hidden />}
      </button>
    </form>
  );
}

/** 欢迎、解锁、建户共用标题栏。左上角给 macOS 的系统窗口按钮留位置。 */
function GateLayout({ children }: { children: ReactNode }) {
  const { t, changeLang, settings, saveSettings, toast } = useWallet();
  return (
    <div className="gate">
      <header className="gate-bar" data-tauri-drag-region data-mac={t.kind === "tauri" && navigator.userAgent.includes("Macintosh") || undefined}>
        <Logo height={33} className="pointer-events-none" />
        <div className="ml-auto flex items-center gap-3">
          <LangSwitch onChange={changeLang} />
          <ThemeToggle
            theme={settings.theme}
            onChange={(theme) => void saveSettings({ theme }).catch((e) => toast("bad", errorText(e)))}
          />
        </div>
      </header>
      <main className="gate-main">
        {children}
        <footer className="gate-credit">
          <CourseIdentity />
        </footer>
      </main>
    </div>
  );
}

function Scene() {
  const m = useM();
  const { head, t } = useWallet();
  const status = head?.connected && head.status;
  return (
    <div className="gate-scene">
      <ReceiptStack />
      <div className="gate-network">
        <span aria-hidden className={cx("size-2 shrink-0 rounded-full", status ? "bg-ok" : head ? "bg-bad" : "bg-off")} />
        {status ? (
          <>
            <span className="truncate font-mono">{status.chain_id}</span>
            <span className="num shrink-0 border-l border-line-strong pl-3">{m.nav.height} {formatInt(status.height)}</span>
          </>
        ) : head ? m.nav.offline : m.nav.connecting}
        {t.kind === "mock" && <span className="shrink-0 text-warn" title={m.nav.demoHint}>{m.nav.demo}</span>}
      </div>
    </div>
  );
}

function CreateStage({ onDone, onBack }: { onDone: () => void; onBack: () => void }) {
  const m = useM();
  const [step, setStep] = useState(0);
  const [busy, setBusy] = useState(false);
  return (
    <GateLayout>
      <div className="gate-panel">
        <div className="gate-content">
          <ol className="mb-8 border-b border-line-strong">
            {m.gate.steps.map((s, i) => (
              <li
                key={s}
                aria-current={i === step ? "step" : undefined}
                className={cx("flex items-center gap-4 border-t border-line-strong py-5", i === step ? "heading t-3" : "text-fg-2")}
              >
                <span className={cx("grid size-8 shrink-0 place-items-center rounded-full text-base", i === step ? "bg-fg text-ink" : "bg-line")}>
                  {i < step ? <Check aria-hidden size={18} className="text-ok" /> : i + 1}
                </span>
                {s}
              </li>
            ))}
          </ol>
          {step === 0 && (
            <button type="button" className="btn" disabled={busy} onClick={onBack}>
              <ArrowLeft size={18} />
              {m.gate.back}
            </button>
          )}
        </div>
      </div>
      <div className="gate-panel bg-(--band)">
        <div className="m-auto w-full max-w-md">
          <CreateAccount onDone={onDone} onCreated={() => setStep(1)} onBusyChange={setBusy} />
        </div>
      </div>
    </GateLayout>
  );
}

/** 第一次打开：没有账户，先建一个。 */
export function Onboarding({ onDone }: { onDone: () => void }) {
  const m = useM();
  const [started, setStarted] = useState(false);
  if (started) return <CreateStage onDone={onDone} onBack={() => setStarted(false)} />;
  return (
    <GateLayout>
      <div className="gate-panel">
        <div className="gate-content">
          <h1 className="heading gate-title text-balance whitespace-pre-line">{m.gate.welcomeTitle}</h1>
          <p className="lede mt-5 whitespace-pre-line">{m.gate.welcomeText}</p>
          <button type="button" autoFocus className="btn btn-primary btn-lg mt-10 w-full" onClick={() => setStarted(true)}>
            {m.gate.start}
            <ArrowRight aria-hidden size={19} />
          </button>
        </div>
      </div>
      <Scene />
    </GateLayout>
  );
}

export function Unlock() {
  const m = useM();
  const { accounts } = useWallet();
  const [name, setName] = useState(() => localStorage.getItem("eondeed.wallet.active"));
  const [creating, setCreating] = useState(false);
  const [busy, setBusy] = useState(false);
  if (creating) return <CreateStage onDone={() => setCreating(false)} onBack={() => setCreating(false)} />;
  const current = accounts.find((a) => a.name === name) ?? accounts[0]!;
  const multiple = accounts.length > 1;
  return (
    <GateLayout>
      <div className="gate-panel">
        <div className="gate-content">
          <h1 className="heading gate-title">{m.gate.unlockTitle}</h1>
          <div className={cx("gate-account", multiple && "gate-picker")}>
            <Identicon value={current.address} size={37} />
            <div className="min-w-0 flex-1">
              <p className="truncate font-semibold">{current.name}</p>
              <p className="truncate font-mono text-sm text-fg-2">{shortHash(current.address, 10, 8)}</p>
            </div>
            {multiple && (
              <>
                <ChevronsUpDown aria-hidden size={18} className="shrink-0 text-fg-2" />
                <select
                  aria-label={m.gate.account}
                  value={current.name}
                  onChange={(e) => setName(e.target.value)}
                  disabled={busy}
                  className="absolute inset-0 size-full cursor-pointer opacity-0"
                >
                  {accounts.map((a) => <option key={a.name} value={a.name}>{a.name}</option>)}
                </select>
              </>
            )}
          </div>
          <UnlockForm key={current.name} name={current.name} onBusyChange={setBusy} />
          <button type="button" className="gate-new" disabled={busy} onClick={() => setCreating(true)}>
            <Plus size={17} aria-hidden />
            {m.gate.newAccount}
          </button>
        </div>
      </div>
      <Scene />
    </GateLayout>
  );
}
