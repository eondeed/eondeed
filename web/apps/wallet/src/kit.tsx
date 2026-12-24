// 钱包界面的通用部件：弹窗、步骤条、侧边抽屉、表单项、金额。
import { formatAmount, isHash, shortHash, splitHash } from "@eondeed/sdk";
import { cx, Identicon } from "@eondeed/ui";
import { BadgeCheck, Check, CircleAlert, X } from "lucide-react";
import { useEffect, useId, useRef, type ReactNode, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWallet } from "./store";
import type { WalletError } from "./types";

function useEscape(onClose: () => void) {
  useEffect(() => {
    const h = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", h);
    return () => window.removeEventListener("keydown", h);
  }, [onClose]);
}

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

// 开着的浮层，后开的在后。只有最上面那一层管键盘。
const layers: HTMLElement[] = [];

/**
 * 弹窗和抽屉打开时，Tab 键只在它里面转；关掉之后焦点回到原来的地方。
 */
function useFocusTrap(ref: RefObject<HTMLElement | null>) {
  useEffect(() => {
    const box = ref.current;
    if (!box) return;
    const before = document.activeElement as HTMLElement | null;
    layers.push(box);
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Tab" || layers[layers.length - 1] !== box) return;
      const items = [...box.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => el.offsetParent !== null);
      if (items.length === 0) {
        e.preventDefault();
        return;
      }
      const first = items[0] as HTMLElement;
      const last = items[items.length - 1] as HTMLElement;
      const at = document.activeElement;
      if (!box.contains(at)) {
        e.preventDefault();
        first.focus();
      } else if (e.shiftKey && at === first) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && at === last) {
        e.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    if (!box.contains(document.activeElement)) box.focus();
    return () => {
      document.removeEventListener("keydown", onKey);
      layers.splice(layers.indexOf(box), 1);
      before?.focus?.();
    };
  }, [ref]);
}

/** 操作流程顶上的步骤条。流程确实是一步接一步的，所以带编号。 */
export function Stepper({ steps, current }: { steps: string[]; current: number }) {
  return (
    <ol className="flex items-center gap-1.5 border-b border-line px-6 py-3">
      {steps.map((s, i) => (
        <li key={s} aria-current={i === current ? "step" : undefined} className={cx("flex items-center gap-1.5", i === current ? "shrink-0" : "min-w-0")}>
          {i > 0 && <span aria-hidden className={cx("h-px w-3 shrink-0", i <= current ? "bg-fg-2" : "bg-line-strong")} />}
          <span
            className={cx(
              "num grid size-5 shrink-0 place-items-center rounded-full text-[0.7rem]",
              i < current ? "bg-ok/20 text-ok" : i === current ? "bg-fg text-ink" : "bg-line text-fg-3",
            )}
          >
            {i < current ? <Check size={12} /> : i + 1}
          </span>
          <span className={cx("truncate text-sm", i === current ? "font-medium text-fg" : "text-fg-3")}>{s}</span>
        </li>
      ))}
    </ol>
  );
}

export function Modal({
  title,
  onClose,
  steps,
  step = 0,
  children,
  footer,
  wide = false,
  locked = false,
}: {
  title: string;
  onClose: () => void;
  steps?: string[];
  step?: number;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
  /** 正在签名时不让关。 */
  locked?: boolean;
}) {
  const titleId = useId();
  const box = useRef<HTMLDivElement>(null);
  useEscape(() => !locked && layers[layers.length - 1] === box.current && onClose());
  useFocusTrap(box);
  useEffect(() => {
    (box.current?.querySelector<HTMLElement>("input:not([disabled]):not([type=checkbox]), textarea:not([disabled]), [data-autofocus]") ?? box.current)?.focus();
  }, [step]);
  return (
    <div className="fixed inset-0 z-40 grid place-items-center bg-black/55 p-6" onMouseDown={(e) => e.target === e.currentTarget && !locked && onClose()}>
      <div
        ref={box}
        role="dialog"
        aria-modal
        aria-labelledby={titleId}
        tabIndex={-1}
        className={cx(
          "animate-modal-in flex max-h-full w-full flex-col overflow-hidden rounded-panel border border-line-strong bg-surface shadow-panel outline-none",
          wide ? "max-w-3xl" : "max-w-xl",
        )}
      >
        <header className="flex items-center justify-between gap-4 px-6 pt-5 pb-4">
          <h2 id={titleId} className="text-lg font-semibold tracking-tight">
            {title}
          </h2>
          <button
            type="button"
            onClick={onClose}
            disabled={locked}
            aria-label="关闭"
            className="grid size-8 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg disabled:opacity-30"
          >
            <X size={18} />
          </button>
        </header>
        {steps && steps.length > 1 && <Stepper steps={steps} current={step} />}
        <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">{children}</div>
        {footer && <footer className="flex items-center justify-end gap-2.5 border-t border-line px-6 py-4">{footer}</footer>}
      </div>
    </div>
  );
}

/** 从右侧滑出的详情抽屉。 */
export function Drawer({ title, onClose, children, wide = false }: { title: ReactNode; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const box = useRef<HTMLElement>(null);
  useEscape(() => layers[layers.length - 1] === box.current && onClose());
  useFocusTrap(box);
  return (
    <div className="fixed inset-0 z-30 flex justify-end bg-black/45" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <aside
        ref={box}
        role="dialog"
        aria-modal
        tabIndex={-1}
        className={cx("animate-drawer-in flex h-full w-full flex-col border-l border-line-strong bg-surface shadow-panel outline-none", wide ? "max-w-2xl" : "max-w-md")}
      >
        <header className="flex items-center justify-between gap-4 border-b border-line px-6 py-4">
          <h2 className="min-w-0 text-lg font-semibold tracking-tight">{title}</h2>
          <button type="button" onClick={onClose} aria-label="关闭" className="grid size-8 shrink-0 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg">
            <X size={18} />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
      </aside>
    </div>
  );
}

export function FormField({ label, hint, error, children }: { label: string; hint?: ReactNode; error?: string; children: ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1.5 block text-sm text-fg-2">{label}</span>
      {children}
      {error ? (
        <span role="alert" className="mt-1.5 block text-sm text-bad">
          {error}
        </span>
      ) : (
        hint && <span className="mt-1.5 block text-sm text-fg-3">{hint}</span>
      )}
    </label>
  );
}

/** 一段提示。tone 决定颜色。 */
export function Notice({ tone = "info", children }: { tone?: "info" | "warn" | "bad" | "ok"; children: ReactNode }) {
  const style = {
    info: "border-line bg-sunken text-fg-2",
    warn: "border-warn/35 bg-warn/10 text-fg",
    bad: "border-bad/40 bg-bad/10 text-fg",
    ok: "border-ok/35 bg-ok/10 text-fg",
  }[tone];
  return (
    <div role={tone === "bad" ? "alert" : "note"} className={cx("flex gap-2.5 rounded-control border px-3.5 py-2.5 text-sm leading-relaxed", style)}>
      {(tone === "warn" || tone === "bad") && <CircleAlert aria-hidden size={16} className={cx("mt-0.5 shrink-0", tone === "bad" ? "text-bad" : "text-warn")} />}
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

/** 把后台的错误说成人话。 */
export function errorText(e: unknown): string {
  const err = e as Partial<WalletError>;
  return err?.message ?? String(e);
}

/** 金额。开着“隐藏金额”时只显示圆点。 */
export function Money({ value, unit = true, className }: { value: string | bigint | undefined; unit?: boolean; className?: string }) {
  const { hidden } = useWallet();
  return (
    <span className={cx("num whitespace-nowrap", className)}>
      {value === undefined ? "—" : hidden ? "••••••" : formatAmount(value)}
      {unit && <span className="ml-1 text-[0.8em] font-normal text-fg-2">RWC</span>}
    </span>
  );
}

/** 给地址找一个名字：本机账户名，或者地址簿里的名字。 */
export function useNames() {
  const { t, accounts } = useWallet();
  const book = useQuery({ queryKey: ["book"], queryFn: () => t.call("book.list") });
  return (address: string): { label: string; own: boolean; verified: boolean } | null => {
    const own = accounts.find((a) => a.address === address);
    if (own) return { label: own.name, own: true, verified: true };
    const c = book.data?.find((x) => x.address === address);
    return c ? { label: c.label, own: false, verified: c.verified } : null;
  };
}

/**
 * 完整的地址，排成四行，每行 24 位。窄的地方也排得整齐，对着念不容易串行。
 * 中间有空格，所以不让手工选中，要复制用旁边的按钮。
 */
export function AddressBlock({ address, className }: { address: string; className?: string }) {
  return (
    <p aria-label={`地址 ${address}`} className={cx("font-mono text-[0.95rem] leading-relaxed select-none", className)}>
      {splitHash(address, 24).map((line) => (
        <span key={line} aria-hidden className="block">
          {line.slice(0, 12)} {line.slice(12)}
        </span>
      ))}
    </p>
  );
}

/** 一个地址：头像、名字（有的话）、截断的地址。 */
export function Who({ address, className }: { address: string; className?: string }) {
  const name = useNames()(address);
  return (
    <span className={cx("inline-flex min-w-0 items-center gap-2", className)} title={address}>
      <Identicon value={address} />
      {name && (
        <span className="inline-flex min-w-0 items-center gap-1">
          <span className="truncate">{name.label}</span>
          {name.own ? (
            <span className="shrink-0 rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">本机</span>
          ) : name.verified ? (
            <BadgeCheck aria-label="已核验" size={14} className="shrink-0 text-ok" />
          ) : (
            <span className="shrink-0 text-xs text-warn">未核验</span>
          )}
        </span>
      )}
      <span className={cx("font-mono text-[0.86em]", name && "text-fg-3")}>{shortHash(address, 6, 4)}</span>
    </span>
  );
}

/**
 * 选收款方：可以直接贴地址，也可以从本机账户和地址簿里挑。
 * 贴进来的地址如果不在地址簿里、或者还没核验，会提醒一句。
 */
export function RecipientInput({
  value,
  onChange,
  exclude,
  label,
}: {
  value: string;
  onChange: (v: string) => void;
  /** 不该出现的地址（通常是自己）。 */
  exclude?: string;
  label: string;
}) {
  const { t, accounts } = useWallet();
  const book = useQuery({ queryKey: ["book"], queryFn: () => t.call("book.list") });
  const names = useNames();
  const v = value.trim().toLowerCase();
  const valid = isHash(v);
  const known = valid ? names(v) : null;
  const options = [
    ...accounts.filter((a) => a.address !== exclude).map((a) => ({ address: a.address, label: a.name, own: true, verified: true })),
    ...(book.data ?? []).filter((c) => c.address !== exclude).map((c) => ({ address: c.address, label: c.label, own: false, verified: c.verified })),
  ];
  return (
    <div className="grid gap-3">
      <FormField
        label={label}
        error={v && !valid ? "地址是 96 位十六进制" : valid && v === exclude ? "这是当前账户自己的地址" : undefined}
        hint="贴上对方的地址，或者从下面挑一个。"
      >
        <textarea
          data-single-line
          value={value}
          onChange={(e) => onChange(e.target.value.replace(/\s+/g, ""))}
          rows={2}
          spellCheck={false}
          aria-invalid={!!v && !valid}
          placeholder="96 位十六进制地址"
          className="input resize-none font-mono text-[0.84rem] break-all"
        />
      </FormField>
      {valid && v !== exclude && (!known || !known.verified) && (
        <Notice tone="warn">
          {known ? `地址簿里“${known.label}”这个地址还没有核验。` : "这个地址不在地址簿里。"}
          地址一旦写错，转出去的东西追不回来。请通过另一个渠道（当面、电话、合同）再核对一遍。
        </Notice>
      )}
      {options.length > 0 && (
        <ul className="max-h-44 divide-y divide-line overflow-y-auto rounded-control border border-line">
          {options.map((o) => (
            <li key={o.address}>
              <button
                type="button"
                onClick={() => onChange(o.address)}
                aria-pressed={o.address === v}
                className={cx("flex w-full items-center gap-2.5 px-3 py-2 text-left text-sm hover:bg-line/60", o.address === v && "bg-line/60")}
              >
                <Identicon value={o.address} />
                <span className="min-w-0 flex-1 truncate">{o.label}</span>
                {o.own ? (
                  <span className="rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">本机</span>
                ) : o.verified ? (
                  <span className="inline-flex items-center gap-1 text-xs text-fg-2">
                    <BadgeCheck size={13} className="text-ok" />
                    已核验
                  </span>
                ) : (
                  <span className="text-xs text-warn">未核验</span>
                )}
                <span className="font-mono text-[0.8rem] text-fg-3">{shortHash(o.address, 6, 4)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function Toasts() {
  const { toasts } = useWallet();
  return (
    <div aria-live="polite" className="pointer-events-none fixed right-5 bottom-5 z-50 grid w-80 gap-2">
      {toasts.map((x) => (
        <div
          key={x.id}
          className={cx(
            "animate-fade-in pointer-events-auto rounded-control border bg-raised px-3.5 py-2.5 text-sm shadow-panel",
            x.tone === "ok" ? "border-ok/40" : x.tone === "bad" ? "border-bad/50" : "border-line-strong",
          )}
        >
          {x.text}
        </div>
      ))}
    </div>
  );
}
