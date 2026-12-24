// 钱包界面的通用部件：弹窗、步骤条、侧边抽屉、表单项、金额。
import { formatAmount, isHash, shortHash, splitHash } from "@eondeed/sdk";
import { cx, Identicon } from "@eondeed/ui";
import { BadgeCheck, Check, CircleAlert, X } from "lucide-react";
import { useEffect, useId, useRef, type ReactNode, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { useM } from "./i18n";
import { useWallet } from "./store";

export { errorText, pickText } from "./errors";

/**
 * 窗口没有系统标题栏，顶上这一条代替它：按住可以拖动窗口，双击放大。
 * 红黄绿三个按钮浮在它的左端。
 */
export function DragStrip() {
  return <div aria-hidden data-tauri-drag-region className="absolute inset-x-0 top-0 z-0 h-11" />;
}

/** 页面开头：大标题，最多一句说明，右边放主要操作。 */
export function PageHead({ title, sub, children }: { title: string; sub?: string; children?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-0">
        <h1 className="text-[1.75rem] leading-tight font-semibold tracking-tight">{title}</h1>
        {sub && <p className="mt-1.5 text-fg-2">{sub}</p>}
      </div>
      {children && <div className="flex items-center gap-2.5">{children}</div>}
    </div>
  );
}

/** 一段内容：标题写在外面，内容放在一整块底色里。 */
export function Section({ title, aside, children, pad = false, className }: { title?: string; aside?: ReactNode; children: ReactNode; pad?: boolean; className?: string }) {
  return (
    <section className={cx("min-w-0", className)}>
      {(title || aside) && (
        <header className="mb-3 flex min-h-8 items-center justify-between gap-4">
          <h2 className="text-[1.05rem] font-semibold">{title}</h2>
          {aside && <div className="flex items-center gap-2 text-sm text-fg-2">{aside}</div>}
        </header>
      )}
      <div className={cx("card overflow-hidden", pad && "p-5")}>{children}</div>
    </section>
  );
}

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

/**
 * 操作流程顶上的步骤条。流程确实是一步接一步的，所以带编号。
 * 步骤多的时候只写当前这一步的名字，其余只留编号，免得挤成省略号。
 */
export function Stepper({ steps, current }: { steps: string[]; current: number }) {
  const brief = steps.length > 5;
  return (
    <ol className="flex items-center gap-1.5 border-b border-line px-6 py-3">
      {steps.map((s, i) => (
        <li key={s} title={s} aria-current={i === current ? "step" : undefined} className={cx("flex items-center gap-1.5", i === current ? "shrink-0" : "min-w-0")}>
          {i > 0 && <span aria-hidden className={cx("h-px w-3 shrink-0", i <= current ? "bg-fg-2" : "bg-line-strong")} />}
          <span
            className={cx(
              "num grid size-5 shrink-0 place-items-center rounded-full text-[0.7rem]",
              i < current ? "bg-ok/20 text-ok" : i === current ? "bg-fg text-ink" : "bg-line text-fg-3",
            )}
          >
            {i < current ? <Check size={12} /> : i + 1}
          </span>
          <span className={cx("truncate text-sm", i === current ? "font-medium text-fg" : brief ? "sr-only" : "text-fg-3")}>{s}</span>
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
  const m = useM();
  const titleId = useId();
  const box = useRef<HTMLDivElement>(null);
  useEscape(() => !locked && layers[layers.length - 1] === box.current && onClose());
  useFocusTrap(box);
  useEffect(() => {
    (box.current?.querySelector<HTMLElement>("input:not([disabled]):not([type=checkbox]), textarea:not([disabled]), [data-autofocus]") ?? box.current)?.focus();
  }, [step]);
  return (
    <div className="fixed inset-0 z-40 grid place-items-center bg-[#060c14]/65 p-6" onMouseDown={(e) => e.target === e.currentTarget && !locked && onClose()}>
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
            aria-label={m.common.close}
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
  const m = useM();
  const box = useRef<HTMLElement>(null);
  useEscape(() => layers[layers.length - 1] === box.current && onClose());
  useFocusTrap(box);
  return (
    <div className="fixed inset-0 z-30 flex justify-end bg-[#060c14]/55" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <aside
        ref={box}
        role="dialog"
        aria-modal
        tabIndex={-1}
        className={cx("animate-drawer-in flex h-full w-full flex-col border-l border-line-strong bg-surface shadow-panel outline-none", wide ? "max-w-2xl" : "max-w-md")}
      >
        <header className="flex items-center justify-between gap-4 border-b border-line px-6 py-4">
          <h2 className="min-w-0 text-lg font-semibold tracking-tight">{title}</h2>
          <button type="button" onClick={onClose} aria-label={m.common.close} className="grid size-8 shrink-0 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg">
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
        <FieldError>{error}</FieldError>
      ) : (
        hint && <span className="mt-1.5 block text-sm text-fg-3">{hint}</span>
      )}
    </label>
  );
}

/** 填错时的说明。带图标，不只靠颜色。 */
export function FieldError({ children }: { children: ReactNode }) {
  return (
    <span role="alert" className="mt-1.5 flex items-start gap-1.5 text-sm text-bad">
      <CircleAlert aria-hidden size={14} className="mt-[0.2em] shrink-0" />
      <span className="min-w-0">{children}</span>
    </span>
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
  const m = useM();
  return (
    <p aria-label={m.common.address(address)} className={cx("font-mono text-[0.95rem] leading-relaxed select-none", className)}>
      {splitHash(address, 24).map((line) => (
        <span key={line} aria-hidden className="block">
          {line.slice(0, 12)} {line.slice(12)}
        </span>
      ))}
    </p>
  );
}

/** 一个地址：头像、名字（有的话）、截断的地址。brief 表示有名字时不再写地址，窄的地方用。 */
export function Who({ address, brief = false, className }: { address: string; brief?: boolean; className?: string }) {
  const m = useM();
  const name = useNames()(address);
  return (
    <span className={cx("inline-flex min-w-0 items-baseline gap-2", className)} title={address}>
      <span className="shrink-0 self-center">
        <Identicon value={address} />
      </span>
      {name && (
        <span className="inline-flex min-w-0 items-baseline gap-1">
          <span className="truncate">{name.label}</span>
          {name.own ? (
            <span className="shrink-0 rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">{m.common.own}</span>
          ) : name.verified ? (
            <BadgeCheck aria-label={m.common.verified} size={14} className="shrink-0 self-center text-ok" />
          ) : (
            <span className="shrink-0 text-xs text-warn">{m.common.unverified}</span>
          )}
        </span>
      )}
      {!(brief && name) && <span className={cx("shrink-0 font-mono text-[0.86em] whitespace-nowrap", name && "text-fg-3")}>{shortHash(address, 6, 4)}</span>}
    </span>
  );
}

/**
 * 选收款方：可以直接贴地址，也可以从本机账户和地址簿里挑。
 * 贴进来的地址如果不在地址簿里、或者还没核验，会提醒一句。这句提醒不能去掉。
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
  const m = useM();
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
        error={v && !valid ? m.common.addressFormat : valid && v === exclude ? m.kit.selfAddress : undefined}
      >
        <textarea
          data-single-line
          value={value}
          onChange={(e) => onChange(e.target.value.replace(/\s+/g, ""))}
          rows={2}
          spellCheck={false}
          aria-invalid={!!v && !valid}
          placeholder={m.common.addressPlaceholder}
          className="input resize-none font-mono text-[0.84rem] break-all"
        />
      </FormField>
      {valid && v !== exclude && (!known || !known.verified) && (
        <Notice tone="warn">{known ? m.kit.notVerified(known.label) : m.kit.notInBook}</Notice>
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
                  <span className="rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">{m.common.own}</span>
                ) : o.verified ? (
                  <span className="inline-flex items-center gap-1 text-xs text-fg-2">
                    <BadgeCheck size={13} className="text-ok" />
                    {m.common.verified}
                  </span>
                ) : (
                  <span className="text-xs text-warn">{m.common.unverified}</span>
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
            "animate-fade-in pointer-events-auto flex items-start gap-2 rounded-control border bg-raised px-3.5 py-2.5 text-sm shadow-panel",
            x.tone === "ok" ? "border-ok/40" : x.tone === "bad" ? "border-bad/50" : "border-line-strong",
          )}
        >
          {x.tone === "bad" && <CircleAlert aria-hidden size={15} className="mt-[0.2em] shrink-0 text-bad" />}
          <span className="min-w-0 break-words">{x.text}</span>
        </div>
      ))}
    </div>
  );
}
