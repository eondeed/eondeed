// 进主界面之前的两道门：第一次用时新建账户，之后每次用口令解锁。
import { formatBytes } from "@eondeed/sdk";
import { CopyButton, cx, Identicon } from "@eondeed/ui";
import { Check, LockKeyhole } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { Mark } from "../brand";
import { AddressBlock, errorText, FormField, Notice } from "../kit";
import { MOCK_PASSWORD } from "../mock";
import { useWallet } from "../store";
import type { KeyEntry } from "../types";

/** 新建账户：起名、设口令，然后备份密钥文件。 */
export function CreateAccount({
  onDone,
  onCancel,
  inModal = false,
}: {
  onDone: (name: string) => void;
  onCancel?: () => void;
  /** 放在弹窗里时，标题由弹窗显示，这里不再重复。 */
  inModal?: boolean;
}) {
  const { t, info, accounts, refreshAccounts, setActive } = useWallet();
  const [name, setName] = useState("");
  const [pw, setPw] = useState("");
  const [pw2, setPw2] = useState("");
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [created, setCreated] = useState<KeyEntry | null>(null);
  const [backup, setBackup] = useState("");

  const nameOk = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$/.test(name);
  const taken = accounts.some((a) => a.name === name);
  const pwOk = pw.length >= info.min_password_len;
  const same = pw === pw2;

  async function create(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const k = await t.call("keys.create", { name, password: pw });
      setPw("");
      setPw2("");
      setCreated(k);
      await refreshAccounts();
      setActive(k.name);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  async function exportKey() {
    if (!created) return;
    setError("");
    const dest = await t.pickSavePath(`${created.name}.key.json`);
    if (!dest) return;
    try {
      setBackup((await t.call("keys.export", { name: created.name, dest })).file);
    } catch (err) {
      setError(errorText(err));
    }
  }

  if (created) {
    return (
      <div className="grid gap-4">
        <div>
          <h2 className="text-xl font-semibold tracking-tight">备份密钥文件</h2>
          <p className="mt-1 text-fg-2">账户 {created.name} 已经建好，地址是：</p>
          <div className="mt-2 flex items-start gap-2">
            <AddressBlock address={created.address} />
            <CopyButton value={created.address} label="复制地址" />
          </div>
        </div>
        <Notice tone="warn">
          私钥存在这台电脑的密钥文件里，用你的口令加密。文件和口令缺一个，账户里的余额和仓单就再也动不了，没有找回的办法。请把密钥文件另存一份到别的地方。
        </Notice>
        {backup ? (
          <Notice tone="ok">
            <span className="inline-flex items-center gap-1.5">
              <Check size={15} className="text-ok" />
              已经另存到
            </span>
            <span className="selectable mt-0.5 block font-mono text-[0.8rem] break-all">{backup}</span>
          </Notice>
        ) : null}
        {error && <Notice tone="bad">{error}</Notice>}
        <div className="flex justify-end gap-2.5">
          <button type="button" className="btn" onClick={() => void exportKey()}>
            {backup ? "再存一份" : "另存密钥文件"}
          </button>
          <button type="button" className={cx("btn", backup && "btn-primary")} onClick={() => onDone(created.name)}>
            {backup ? "进入钱包" : "以后再备份"}
          </button>
        </div>
      </div>
    );
  }

  return (
    <form onSubmit={(e) => void create(e)} className="grid gap-4">
      <div>
        {!inModal && <h2 className="text-xl font-semibold tracking-tight">新建账户</h2>}
        <p className={inModal ? "text-fg-2" : "mt-1 text-fg-2"}>钱包会在本机生成三把后量子密钥，用你的口令加密保存。</p>
      </div>
      <FormField
        label="账户名"
        hint="只在这台电脑上用来区分账户，不会上链。"
        error={name && !nameOk ? "只能用字母、数字、下划线和连字符，最长 32 个字符" : taken ? "已经有一个同名的账户" : undefined}
      >
        <input value={name} onChange={(e) => setName(e.target.value.trim())} aria-invalid={!!name && (!nameOk || taken)} spellCheck={false} autoComplete="off" placeholder="例如 warehouse-a" className="input" />
      </FormField>
      <FormField label="口令" error={pw && !pwOk ? `至少 ${info.min_password_len} 个字符` : undefined} hint={`至少 ${info.min_password_len} 个字符。每次打开钱包都要输入。`}>
        <input type="password" value={pw} onChange={(e) => setPw(e.target.value)} aria-invalid={!!pw && !pwOk} autoComplete="new-password" className="input" />
      </FormField>
      <FormField label="再输一次口令" error={pw2 && !same ? "两次输入的口令不一样" : undefined}>
        <input type="password" value={pw2} onChange={(e) => setPw2(e.target.value)} aria-invalid={!!pw2 && !same} autoComplete="new-password" className="input" />
      </FormField>
      <label className="flex items-start gap-2.5 text-sm">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="mt-1 size-4 accent-[var(--text)]" />
        <span>我知道口令没有找回功能：忘了口令，这个账户就再也打不开。</span>
      </label>
      {error && <Notice tone="bad">{error}</Notice>}
      <div className="flex justify-end gap-2.5">
        {onCancel && (
          <button type="button" className="btn" onClick={onCancel}>
            取消
          </button>
        )}
        <button type="submit" className="btn btn-primary" disabled={!nameOk || taken || !pwOk || !same || !pw2 || !ack || busy}>
          {busy ? "正在生成密钥" : "创建账户"}
        </button>
      </div>
    </form>
  );
}

/** 用口令解锁一个账户。 */
export function UnlockForm({ name, onDone, onCancel }: { name: string; onDone: () => void; onCancel?: () => void }) {
  const { t, refreshAccounts, setActive } = useWallet();
  const [pw, setPw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function unlock(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await t.call("session.unlock", { name, password: pw });
      setPw("");
      await refreshAccounts();
      setActive(name);
      onDone();
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  }

  return (
    <form onSubmit={(e) => void unlock(e)} className="grid gap-4">
      <FormField label={`账户 ${name} 的口令`} error={error || undefined} hint={import.meta.env.VITE_MOCK === "1" ? `演示账户的口令是 ${MOCK_PASSWORD}` : undefined}>
        <input
          key={name}
          type="password"
          value={pw}
          onChange={(e) => setPw(e.target.value)}
          aria-invalid={!!error}
          autoComplete="current-password"
          autoFocus
          className="input"
        />
      </FormField>
      <div className="flex justify-end gap-2.5">
        {onCancel && (
          <button type="button" className="btn" onClick={onCancel}>
            取消
          </button>
        )}
        <button type="submit" className="btn btn-primary" disabled={!pw || busy}>
          {busy ? "正在解锁" : "解锁"}
        </button>
      </div>
    </form>
  );
}

function Stage({ children, aside }: { children: ReactNode; aside?: ReactNode }) {
  const { t } = useWallet();
  return (
    <div className="grid h-full grid-rows-[auto_1fr] overflow-y-auto">
      {t.kind === "mock" ? (
        <p className="border-b border-line bg-warn/10 px-6 py-1.5 text-center text-sm">演示数据：这里没有连接钱包后台，账户、余额和交易都是编的。</p>
      ) : (
        <span />
      )}
      <div className="mx-auto grid w-full max-w-5xl content-center items-center gap-x-12 gap-y-8 px-8 py-10 lg:grid-cols-[1fr_27rem]">
        <div className="max-w-md">
          <div className="flex items-center gap-3">
            <Mark size={42} />
            <span className="text-2xl font-semibold tracking-tight">EonDeed 钱包</span>
          </div>
          {aside}
        </div>
        <div className="rounded-panel border border-line bg-surface p-7 shadow-panel">{children}</div>
      </div>
    </div>
  );
}

const KEYS = [
  { name: "ML-DSA-44", use: "每笔交易都用它签名", bytes: 2420, dot: "bg-mldsa" },
  { name: "SLH-DSA-128s", use: "长期仓单再加签一次", bytes: 7856, dot: "bg-slhdsa" },
  { name: "ML-KEM-768", use: "别人用它把仓单资料加密给你", bytes: 0, dot: "bg-fg-3" },
];

/** 第一次打开：没有账户，先建一个。 */
export function Onboarding({ onDone }: { onDone: () => void }) {
  return (
    <Stage
      aside={
        <>
          <p className="mt-6 text-lg leading-relaxed text-fg-2">管理仓单和 RWC 的桌面钱包。私钥只留在这台电脑上，每笔交易先看清摘要再签名。</p>
          <ul className="mt-8 grid gap-3.5">
            {KEYS.map((k) => (
              <li key={k.name} className="flex items-baseline gap-3">
                <span aria-hidden className={cx("size-2 shrink-0 translate-y-[-1px] rounded-full", k.dot)} />
                <span className="w-32 shrink-0 font-medium">{k.name}</span>
                <span className="text-fg-2">
                  {k.use}
                  {k.bytes > 0 && <span className="num text-fg-3">，签名 {formatBytes(k.bytes)}</span>}
                </span>
              </li>
            ))}
          </ul>
        </>
      }
    >
      <CreateAccount onDone={onDone} />
    </Stage>
  );
}

/** 锁屏：选一个账户，输入口令。 */
export function Unlock() {
  const { accounts } = useWallet();
  const remembered = localStorage.getItem("eondeed.wallet.active");
  const [name, setName] = useState(accounts.find((a) => a.name === remembered)?.name ?? accounts[0]?.name ?? "");
  const [creating, setCreating] = useState(false);
  return (
    <Stage
      aside={
        <p className="mt-6 flex items-start gap-2.5 text-lg leading-relaxed text-fg-2">
          <LockKeyhole size={20} className="mt-1 shrink-0" />
          钱包已上锁。输入口令之后才能查看账户和签名。
        </p>
      }
    >
      {creating ? (
        <CreateAccount onDone={() => setCreating(false)} onCancel={() => setCreating(false)} />
      ) : (
        <div className="grid gap-5">
          <h2 className="text-xl font-semibold tracking-tight">解锁钱包</h2>
          {accounts.length > 1 && (
            <div role="radiogroup" aria-label="账户" className="grid max-h-52 gap-1.5 overflow-y-auto">
              {accounts.map((a) => (
                <button
                  key={a.name}
                  type="button"
                  role="radio"
                  aria-checked={a.name === name}
                  onClick={() => setName(a.name)}
                  className={cx(
                    "flex items-center gap-3 rounded-control border px-3 py-2.5 text-left",
                    a.name === name ? "border-fg-2 bg-raised" : "border-line hover:border-line-strong",
                  )}
                >
                  <Identicon value={a.address} size={26} />
                  <span className="min-w-0 flex-1 truncate font-medium">{a.name}</span>
                  <span className="font-mono text-[0.8rem] text-fg-3">
                    {a.address.slice(0, 6)}…{a.address.slice(-4)}
                  </span>
                </button>
              ))}
            </div>
          )}
          <UnlockForm name={name} onDone={() => undefined} />
          <button type="button" className="link w-fit text-sm text-fg-2" onClick={() => setCreating(true)}>
            新建一个账户
          </button>
        </div>
      )}
    </Stage>
  );
}
