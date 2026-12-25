// 钱包界面的通用部件：弹窗、步骤条、侧边抽屉、表单项、金额。
import { formatAmount, isHash, shortHash, splitHash } from "@eondeed/sdk";
import { cx, Identicon, Skeleton } from "@eondeed/ui";
import { BadgeCheck, CircleAlert, Search, X } from "lucide-react";
import { useEffect, useId, useRef, type ReactNode, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { errorText } from "./errors";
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
    <div className="page-head">
      <div className="min-w-0">
        {/* 和按钮一样高，右边有没有按钮，各页的标题都在同一个高度上。 */}
        <h1 className="heading t-1 flex min-h-11 items-center">{title}</h1>
        {sub && <p className="lede mt-1">{sub}</p>}
      </div>
      {children && <div className="flex items-center gap-3">{children}</div>}
    </div>
  );
}

/** 页面里的一段。band 换一层底色，铺到内容区两边。 */
export function Section({ title, aside, band = false, children }: { title?: string; aside?: ReactNode; band?: boolean; children: ReactNode }) {
  return (
    <section className={cx("section", band && "section-band")}>
      {(title || aside) && (
        <header className="section-head">
          <h2 className="heading t-2 min-w-0 truncate">{title}</h2>
          {aside && <div className="flex flex-wrap items-center gap-2.5 text-fg-2">{aside}</div>}
        </header>
      )}
      {children}
    </section>
  );
}

/** 字段列表：名称在左，值在右，一行一条线。 */
export function Fields({ children, className }: { children: ReactNode; className?: string }) {
  return <dl className={cx("fields", className)}>{children}</dl>;
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <div>
      <dt title={hint}>
        {/* 有解释的标签画一条虚线，提示可以悬停。 */}
        <span className={hint ? "cursor-help underline decoration-dotted decoration-[var(--text-3)] underline-offset-4" : undefined}>{label}</span>
      </dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

/** 没有内容时的说明。 */
export function Empty({ title }: { title: string }) {
  return <p className="py-3 text-fg-2">{title}</p>;
}

/** 只在本机筛选列表。Esc 清空后继续输入。 */
export function ListFilter({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  const m = useM();
  const input = useRef<HTMLInputElement>(null);
  return (
    <div className="relative mb-6 max-w-md">
      <Search aria-hidden size={17} className="pointer-events-none absolute top-1/2 left-3.5 -translate-y-1/2 text-fg-2" />
      <input
        ref={input}
        role="searchbox"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && !e.nativeEvent.isComposing) onChange("");
        }}
        aria-label={label}
        placeholder={label}
        spellCheck={false}
        autoComplete="off"
        className="input px-11"
      />
      {value && (
        <button
          type="button"
          aria-label={m.common.clearSearch}
          className="absolute top-1/2 right-1 grid size-9 -translate-y-1/2 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg"
          onClick={() => { onChange(""); input.current?.focus(); }}
        >
          <X size={17} />
        </button>
      )}
    </div>
  );
}

export function Failed({ title, error, onRetry }: { title: string; error: unknown; onRetry: () => void }) {
  const m = useM().common;
  return (
    <div role="alert" className="py-3">
      <p className="heading t-3">{title}</p>
      <p className="selectable mt-2 text-fg-2">{errorText(error)}</p>
      <button type="button" onClick={onRetry} className="btn mt-5">
        {m.reload}
      </button>
    </div>
  );
}

/** 列表还没取到时占位。 */
export function ListSkeleton() {
  return (
    <div aria-busy className="grid gap-4 py-2">
      {[0, 1, 2].map((i) => (
        <Skeleton key={i} className="h-7" />
      ))}
    </div>
  );
}

/** Esc 关掉最上面的一层，一次只关一层。输入法正在选字时的 Esc 是取消选字，不算。 */
function useEscape(ref: RefObject<HTMLElement | null>, onClose: () => void) {
  useEffect(() => {
    const h = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || e.isComposing || layers[layers.length - 1] !== ref.current) return;
      e.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", h);
    return () => window.removeEventListener("keydown", h);
  }, [ref, onClose]);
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

/** 流程走到哪一步：一步一段，走过的和正在走的填满。 */
export function Stepper({ steps, current }: { steps: string[]; current: number }) {
  return (
    <ol className="steps">
      {steps.map((s, i) => (
        <li key={s} data-reached={i <= current || undefined} aria-current={i === current ? "step" : undefined} className={i === current ? "font-semibold" : "text-fg-2"}>
          {s}
        </li>
      ))}
    </ol>
  );
}

function CloseButton({ onClick, disabled }: { onClick: () => void; disabled?: boolean }) {
  const m = useM();
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-label={m.common.close}
      className="-mr-2 grid size-9 shrink-0 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg disabled:opacity-30"
    >
      <X size={20} />
    </button>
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
  const scroll = useRef<HTMLDivElement>(null);
  useEscape(box, () => !locked && onClose());
  useFocusTrap(box);
  useEffect(() => {
    // 每一步都从头看起，不停在上一步滚到的地方。
    scroll.current?.scrollTo(0, 0);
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
        data-wide={wide || undefined}
        className="sheet animate-modal-in flex max-h-full flex-col overflow-hidden rounded-control border border-line-strong shadow-panel outline-none"
      >
        <header className="flex items-start justify-between gap-4 px-7 pt-6 pb-4">
          <h2 id={titleId} className="heading t-2 pt-0.5">
            {title}
          </h2>
          <CloseButton onClick={onClose} disabled={locked} />
        </header>
        {steps && steps.length > 1 && (
          <div className="px-7 pt-1 pb-2">
            <Stepper steps={steps} current={step} />
          </div>
        )}
        <div ref={scroll} className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto px-7 pt-3 pb-6">
          <div className="sheet-body">{children}</div>
        </div>
        {footer && <footer className="flex flex-wrap items-center justify-end gap-3 border-t border-line-strong px-7 py-4">{footer}</footer>}
      </div>
    </div>
  );
}

/** 内容多的流程不用弹窗，占整页。里面的分法与弹窗相同：步骤（只有一两步的不列）、内容、底部的按钮。 */
export function PageFrame({
  title,
  actions,
  steps,
  step,
  children,
  footer,
}: {
  title: string;
  /** 标题右边的按钮，放对这一页内容做的事。 */
  actions?: ReactNode;
  steps?: string[];
  step: number;
  children: ReactNode;
  footer?: ReactNode;
}) {
  const box = useRef<HTMLDivElement>(null);
  const seen = useRef(step);
  useEffect(() => {
    if (seen.current === step) return;
    seen.current = step;
    // 换了一步，从头看起。
    box.current?.closest("main")?.scrollTo(0, 0);
    (box.current?.querySelector<HTMLElement>("[data-autofocus]") ?? box.current)?.focus({ preventScroll: true });
  }, [step]);
  return (
    <>
      <PageHead title={title}>{actions}</PageHead>
      <div ref={box} tabIndex={-1} className="section outline-none">
        {steps && <Stepper steps={steps} current={step} />}
        <div className={cx("mb-7", steps && "mt-7")}>{children}</div>
        {/* 按钮和上面右边那一列对齐。 */}
        {footer && (
          <footer className="part">
            <span />
            <div className="flex flex-wrap items-center gap-3">{footer}</div>
          </footer>
        )}
      </div>
    </>
  );
}

/** 从右侧滑出的详情抽屉。 */
export function Drawer({ title, onClose, children, wide = false }: { title: ReactNode; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const titleId = useId();
  const box = useRef<HTMLElement>(null);
  useEscape(box, onClose);
  useFocusTrap(box);
  return (
    <div className="fixed inset-0 z-30 flex justify-end bg-[#060c14]/55" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <aside
        ref={box}
        role="dialog"
        aria-modal
        aria-labelledby={titleId}
        tabIndex={-1}
        data-wide={wide || undefined}
        className="sheet sheet-side animate-drawer-in flex h-full flex-col border-l border-line-strong shadow-panel outline-none"
      >
        <header className="flex items-start justify-between gap-4 px-7 pt-6 pb-4">
          <h2 id={titleId} className="heading t-2 min-w-0 pt-0.5">
            {title}
          </h2>
          <CloseButton onClick={onClose} />
        </header>
        <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto px-7 pt-1 pb-7">
          <div className="sheet-body grid gap-7">{children}</div>
        </div>
      </aside>
    </div>
  );
}

export function FormField({
  label,
  required = false,
  hint,
  error,
  children,
}: {
  label: ReactNode;
  /** 标一个星号。只在有的必填、有的选填的表单里用。 */
  required?: boolean;
  hint?: ReactNode;
  error?: string;
  children: ReactNode;
}) {
  return (
    <label className="block">
      <span className="mb-1.5 block font-medium">
        {label}
        {required && (
          <span aria-hidden className="ml-0.5 text-bad">
            *
          </span>
        )}
      </span>
      {children}
      {error ? <FieldError>{error}</FieldError> : hint && <span className="mt-1.5 block text-fg-2">{hint}</span>}
    </label>
  );
}

/** 填错时的说明。带图标，不只靠颜色。 */
export function FieldError({ children }: { children: ReactNode }) {
  return (
    <span role="alert" className="mt-1.5 flex items-start gap-1.5 text-[0.95rem] text-bad">
      <CircleAlert aria-hidden size={15} className="mt-[0.28em] shrink-0" />
      <span className="min-w-0">{children}</span>
    </span>
  );
}

/** 一段提示。平常的说明就是一段字，要人留意的才加底色和边框。 */
export function Notice({ tone = "info", action, children }: { tone?: "info" | "warn" | "bad" | "ok"; action?: ReactNode; children: ReactNode }) {
  if (tone === "info") {
    return (
      <div role="note" className="text-fg-2">
        {children}
      </div>
    );
  }
  const style = {
    warn: "border-warn/35 bg-warn/10",
    bad: "border-bad/40 bg-bad/10",
    ok: "border-ok/35 bg-ok/10",
  }[tone];
  return (
    <div
      role={tone === "bad" ? "alert" : "note"}
      className={cx("flex flex-wrap items-center justify-between gap-x-6 gap-y-3 rounded-control border px-4 py-3", style)}
    >
      <div className="flex min-w-[min(100%,16rem)] flex-1 gap-3">
        {tone !== "ok" && <CircleAlert aria-hidden size={18} className={cx("mt-[0.25em] shrink-0", tone === "bad" ? "text-bad" : "text-warn")} />}
        <div className="min-w-0 flex-1">{children}</div>
      </div>
      {action}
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
  required = false,
  missing,
}: {
  value: string;
  onChange: (v: string) => void;
  /** 不该出现的地址（通常是自己）。 */
  exclude?: string;
  label: string;
  required?: boolean;
  /** 没填时的说明。给了才显示。 */
  missing?: string;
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
        required={required}
        error={v && !valid ? m.common.addressFormat : valid && v === exclude ? m.kit.selfAddress : !v ? missing : undefined}
      >
        <textarea
          data-single-line
          data-field="recipient"
          value={value}
          onChange={(e) => onChange(e.target.value.replace(/\s+/g, ""))}
          rows={2}
          spellCheck={false}
          aria-invalid={v ? !valid : !!missing}
          aria-required={required}
          placeholder={m.common.addressPlaceholder}
          className="input resize-none font-mono text-[0.86em] break-all"
        />
      </FormField>
      {valid && v !== exclude && (!known || !known.verified) && (
        <Notice tone="warn">{known ? m.kit.notVerified(known.label) : m.kit.notInBook}</Notice>
      )}
      {options.length > 0 && (
        <ul className="picker">
          {options.map((o) => (
            <li key={o.address}>
              <button type="button" onClick={() => onChange(o.address)} aria-pressed={o.address === v}>
                <Identicon value={o.address} />
                <span className="min-w-0 flex-1 truncate">{o.label}</span>
                {o.own ? (
                  <span className="rounded-chip bg-line px-1.5 py-px text-xs text-fg-2">{m.common.own}</span>
                ) : o.verified ? (
                  <span className="inline-flex items-center gap-1 text-sm text-fg-2">
                    <BadgeCheck size={14} className="text-ok" />
                    {m.common.verified}
                  </span>
                ) : (
                  <span className="text-sm text-warn">{m.common.unverified}</span>
                )}
                <span className="font-mono text-[0.86em] text-fg-2">{shortHash(o.address, 6, 4)}</span>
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
    <div aria-live="polite" className="pointer-events-none fixed right-5 bottom-5 z-50 grid w-88 gap-2">
      {toasts.map((x) => (
        <div
          key={x.id}
          className={cx(
            "animate-fade-in pointer-events-auto flex items-start gap-2.5 rounded-control border bg-raised px-4 py-3 shadow-panel",
            x.tone === "ok" ? "border-ok/40" : x.tone === "bad" ? "border-bad/50" : "border-line-strong",
          )}
        >
          {x.tone === "bad" && <CircleAlert aria-hidden size={17} className="mt-[0.28em] shrink-0 text-bad" />}
          <span className="min-w-0 break-words">{x.text}</span>
        </div>
      ))}
    </div>
  );
}
