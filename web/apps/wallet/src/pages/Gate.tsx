// 进主界面之前的两道门：第一次用时新建账户，之后每次用口令解锁。
import { cx, CopyButton, Identicon, LangSwitch, Logo, Mark } from "@eondeed/ui";
import { ArrowLeft, ArrowRight, Check, LoaderCircle } from "lucide-react";
import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { useM } from "../i18n";
import { AddressBlock, DragStrip, errorText, FieldError, FormField, Notice } from "../kit";
import { MOCK_PASSWORD } from "../mock";
import { useWallet } from "../store";
import type { KeyEntry } from "../types";

/** 新建账户：起名、设口令，然后备份密钥文件。 */
export function CreateAccount({
  onDone,
  onCancel,
  onCreated,
  inModal = false,
}: {
  onDone: (name: string) => void;
  onCancel?: () => void;
  /** 账户建好、进入备份那一步时通知外面。 */
  onCreated?: () => void;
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

  async function create(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const k = await t.call("keys.create", { name, password: pw });
      setPw("");
      setPw2("");
      setCreated(k);
      onCreated?.();
      await refreshAccounts();
      setActive(k.name);
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  async function exportKey() {
    if (!created) return;
    setError(null);
    try {
      const dest = await t.pickSavePath(`${created.name}.key.json`);
      if (dest) setBackup((await t.call("keys.export", { name: created.name, dest })).file);
    } catch (err) {
      setError(err);
    }
  }

  if (created) {
    return (
      <div className="grid gap-5">
        {!inModal && <h2 className="text-2xl font-semibold tracking-tight">{m.gate.backupTitle}</h2>}
        <div>
          <p className="mb-1.5 text-sm text-fg-2">{created.name}</p>
          <div className="flex items-start gap-2">
            <AddressBlock address={created.address} />
            <CopyButton value={created.address} label={m.common.copyAddress} />
          </div>
        </div>
        <Notice tone="warn">{m.gate.backupWarn}</Notice>
        {backup && (
          <Notice tone="ok">
            <span className="inline-flex items-center gap-1.5">
              <Check size={15} className="text-ok" />
              {m.gate.backupSaved}
            </span>
            <span className="selectable mt-0.5 block font-mono text-[0.8rem] break-all">{backup}</span>
          </Notice>
        )}
        {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        <div className="grid gap-2.5">
          {backup ? (
            <button type="button" className="btn btn-primary btn-lg" onClick={() => onDone(created.name)}>
              {inModal ? m.common.done : m.gate.enter}
            </button>
          ) : (
            <button type="button" className="btn btn-primary btn-lg" onClick={() => void exportKey()}>
              {m.gate.backupSave}
            </button>
          )}
          <button type="button" className="btn btn-lg border-transparent text-fg-2" onClick={() => (backup ? void exportKey() : onDone(created.name))}>
            {backup ? m.gate.backupAgain : m.gate.backupLater}
          </button>
        </div>
      </div>
    );
  }

  return (
    <form onSubmit={(e) => void create(e)} className="grid gap-4">
      {!inModal && <h2 className="mb-1 text-2xl font-semibold tracking-tight">{m.gate.createTitle}</h2>}
      <FormField label={m.gate.name} error={name && !nameOk ? m.gate.nameInvalid : taken ? m.gate.nameTaken : undefined}>
        <input
          value={name}
          onChange={(e) => setName(e.target.value.trim())}
          aria-invalid={!!name && (!nameOk || taken)}
          autoFocus
          spellCheck={false}
          autoComplete="off"
          placeholder={m.gate.namePlaceholder}
          className="input"
        />
      </FormField>
      <FormField label={m.gate.password} error={pw && !pwOk ? m.gate.passwordMin(info.min_password_len) : undefined}>
        <input type="password" value={pw} onChange={(e) => setPw(e.target.value)} aria-invalid={!!pw && !pwOk} autoComplete="new-password" className="input" />
      </FormField>
      <FormField label={m.gate.passwordAgain} error={pw2 && !same ? m.gate.passwordMismatch : undefined}>
        <input type="password" value={pw2} onChange={(e) => setPw2(e.target.value)} aria-invalid={!!pw2 && !same} autoComplete="new-password" className="input" />
      </FormField>
      <label className="flex items-start gap-2.5 py-1 text-sm">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="mt-0.5 size-4 shrink-0 accent-[var(--text)]" />
        <span>{m.gate.ack}</span>
      </label>
      {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
      <div className={inModal ? "flex justify-end gap-2.5" : "grid gap-2.5"}>
        {inModal && onCancel && (
          <button type="button" className="btn" onClick={onCancel}>
            {m.common.cancel}
          </button>
        )}
        <button type="submit" className={cx("btn btn-primary", !inModal && "btn-lg")} disabled={!nameOk || taken || !pwOk || !same || !pw2 || !ack || busy}>
          {busy ? m.gate.creating : m.gate.create}
        </button>
      </div>
    </form>
  );
}

/** 用口令解锁一个账户：口令框和方形箭头按钮并排，回车也行。 */
export function UnlockForm({ name, onDone }: { name: string; onDone?: () => void }) {
  const m = useM();
  const { t, refreshAccounts, setActive } = useWallet();
  const [pw, setPw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const input = useRef<HTMLInputElement>(null);

  async function unlock(e: FormEvent) {
    e.preventDefault();
    if (!pw || busy) return;
    setBusy(true);
    setError(null);
    try {
      await t.call("session.unlock", { name, password: pw });
      setPw("");
      await refreshAccounts();
      setActive(name);
      onDone?.();
    } catch (err) {
      setError(err);
      setBusy(false);
      // 选中输错的口令，直接重输就能盖掉。
      input.current?.select();
    }
  }

  return (
    <form onSubmit={(e) => void unlock(e)} className="w-full">
      <div className="flex gap-2.5">
        <input
          ref={input}
          type="password"
          value={pw}
          onChange={(e) => {
            setPw(e.target.value);
            setError(null);
          }}
          aria-label={m.gate.password}
          aria-invalid={error !== null}
          placeholder={m.gate.password}
          autoComplete="current-password"
          autoFocus
          className="input h-[46px] flex-1"
        />
        <button
          type="submit"
          aria-label={busy ? m.gate.unlocking : m.gate.unlock}
          title={m.gate.unlock}
          disabled={!pw || busy}
          className="btn btn-primary size-[46px] shrink-0 p-0"
        >
          {busy ? <LoaderCircle size={19} className="animate-spin" /> : <ArrowRight size={19} />}
        </button>
      </div>
      {error !== null ? (
        <FieldError>{errorText(error)}</FieldError>
      ) : (
        import.meta.env.VITE_MOCK === "1" && <span className="mt-1.5 block text-sm text-fg-3">{m.gate.mockPassword(MOCK_PASSWORD)}</span>
      )}
    </form>
  );
}

/** 右上角的语言切换。放在朱红底上时换一套颜色，保证看得清。 */
function LangCorner({ onBrand = false }: { onBrand?: boolean }) {
  const { changeLang } = useWallet();
  return (
    <div className="absolute top-5 right-5 z-10">
      <LangSwitch onChange={changeLang} onBrand={onBrand} />
    </div>
  );
}

/** 左边一栏、右边一块。欢迎页和新建账户共用。 */
function Split({ left, children }: { left: ReactNode; children: ReactNode }) {
  return (
    <div className="relative flex h-full">
      <DragStrip />
      <div className="flex w-[386px] shrink-0 flex-col bg-surface p-10 pt-20">{left}</div>
      <div className="relative min-w-0 flex-1">{children}</div>
    </div>
  );
}

/** 新建账户的整页版本：左边是两步的进度，右边是表单。 */
function CreateStage({ onDone, onBack }: { onDone: () => void; onBack: () => void }) {
  const m = useM();
  const [step, setStep] = useState(0);
  return (
    <Split
      left={
        <>
          <Logo height={42} className="-ml-1 self-start" />
          <ol className="mt-12 grid">
            {m.gate.steps.map((s, i) => (
              <li key={s} aria-current={i === step ? "step" : undefined} className="relative flex items-center gap-3.5 pb-8 last:pb-0">
                {i < m.gate.steps.length - 1 && <span aria-hidden className={cx("absolute top-7 bottom-0 left-3.5 w-px", i < step ? "bg-fg-2" : "bg-line-strong")} />}
                <span
                  className={cx(
                    "num grid size-7 shrink-0 place-items-center rounded-full text-sm",
                    i < step ? "bg-ok/20 text-ok" : i === step ? "bg-fg text-ink" : "border border-line-strong text-fg-3",
                  )}
                >
                  {i < step ? <Check size={15} /> : i + 1}
                </span>
                <span className={i === step ? "font-medium" : "text-fg-2"}>{s}</span>
              </li>
            ))}
          </ol>
          {step === 0 && (
            <button type="button" className="mt-auto flex w-fit items-center gap-2 text-fg-2 hover:text-fg" onClick={onBack}>
              <ArrowLeft size={16} />
              {m.gate.back}
            </button>
          )}
        </>
      }
    >
      <LangCorner />
      <div className="grid h-full overflow-y-auto px-8 py-16">
        <div className="m-auto w-full max-w-[400px]">
          <CreateAccount onDone={onDone} onCreated={() => setStep(1)} />
        </div>
      </div>
    </Split>
  );
}

/** 第一次打开：没有账户，先建一个。 */
export function Onboarding({ onDone }: { onDone: () => void }) {
  const m = useM();
  const [started, setStarted] = useState(false);
  if (started) return <CreateStage onDone={onDone} onBack={() => setStarted(false)} />;
  return (
    <Split
      left={
        <>
          <Logo height={42} className="-ml-1 self-start" />
          <h1 className="mt-12 text-[2rem] leading-tight font-semibold tracking-tight text-balance">{m.gate.welcomeTitle}</h1>
          <p className="mt-4 text-fg-2">{m.gate.welcomeText}</p>
          <button type="button" autoFocus className="btn btn-primary btn-lg mt-auto w-full" onClick={() => setStarted(true)}>
            {m.gate.start}
          </button>
        </>
      }
    >
      <LangCorner onBrand />
      {/* 底色固定用标准朱红，两种主题一样；上面是 kit 的反白版图形。 */}
      <div className="grid h-full place-items-center bg-[#e4412a]">
        <Mark tone="white" size={340} />
      </div>
    </Split>
  );
}

/** 锁屏：整窗居中一列。选账户，输入口令。 */
export function Unlock() {
  const m = useM();
  const { accounts } = useWallet();
  const remembered = localStorage.getItem("eondeed.wallet.active");
  const [name, setName] = useState(accounts.find((a) => a.name === remembered)?.name ?? accounts[0]?.name ?? "");
  const [creating, setCreating] = useState(false);
  if (creating) return <CreateStage onDone={() => setCreating(false)} onBack={() => setCreating(false)} />;
  const current = accounts.find((a) => a.name === name);
  return (
    <div className="relative grid h-full overflow-y-auto">
      <DragStrip />
      <LangCorner />
      <main className="z-[1] m-auto flex w-[336px] flex-col items-center py-16">
        <Mark size={76} />
        <h1 className="mt-6 text-2xl font-semibold tracking-tight">{m.gate.welcomeBack}</h1>
        {accounts.length > 1 ? (
          <div className="relative mt-6 w-full">
            {current && (
              <span className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2">
                <Identicon value={current.address} size={24} />
              </span>
            )}
            <select aria-label={m.gate.account} value={name} onChange={(e) => setName(e.target.value)} className="input select h-[46px] pl-12 font-medium">
              {accounts.map((a) => (
                <option key={a.name} value={a.name}>
                  {a.name}
                </option>
              ))}
            </select>
          </div>
        ) : (
          current && (
            <p className="mt-3 flex items-center gap-2 text-fg-2">
              <Identicon value={current.address} size={20} />
              {current.name}
            </p>
          )
        )}
        <div className={cx("w-full", accounts.length > 1 ? "mt-2.5" : "mt-6")}>
          <UnlockForm key={name} name={name} />
        </div>
        <button type="button" className="mt-8 text-sm text-fg-2 hover:text-fg" onClick={() => setCreating(true)}>
          {m.gate.newAccount}
        </button>
      </main>
    </div>
  );
}
