import { clsx, type ClassValue } from "clsx";
import { Check, CircleX, Copy, Moon, Sun } from "lucide-react";
import {
  createContext,
  useContext,
  useEffect,
  useState,
  type ComponentType,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useMessages } from "./i18n";
import { uiText } from "./text";

export function cx(...v: ClassValue[]): string {
  return clsx(v);
}

// ---------------------------------------------------------------------------
// 链接。组件库不绑定具体的路由库，由应用提供渲染站内链接的组件。

export interface LinkProps {
  href: string;
  className?: string;
  title?: string;
  children?: ReactNode;
  "aria-label"?: string;
}

const LinkContext = createContext<ComponentType<LinkProps>>((p) => <a {...p} />);

export const LinkProvider = LinkContext.Provider;

export function AppLink(props: LinkProps) {
  const L = useContext(LinkContext);
  return <L {...props} />;
}

// ---------------------------------------------------------------------------
// 主题

export type Theme = "dark" | "light";

const THEME_KEY = "eondeed.theme";

function initialTheme(): Theme {
  const saved = localStorage.getItem(THEME_KEY);
  if (saved === "dark" || saved === "light") return saved;
  return "dark";
}

export function useTheme(): [Theme, (t: Theme) => void] {
  const [theme, setTheme] = useState<Theme>(initialTheme);
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem(THEME_KEY, theme);
  }, [theme]);
  return [theme, setTheme];
}

export function ThemeToggle({ theme, onChange }: { theme: Theme; onChange: (t: Theme) => void }) {
  const m = useMessages(uiText);
  const next = theme === "dark" ? "light" : "dark";
  const label = next === "light" ? m.toLight : m.toDark;
  return (
    <button
      type="button"
      onClick={() => onChange(next)}
      aria-label={label}
      title={label}
      className="grid size-9 place-items-center rounded-control border border-line text-fg-2 transition-colors hover:border-line-strong hover:text-fg"
    >
      {theme === "dark" ? <Sun size={16} /> : <Moon size={16} />}
    </button>
  );
}

// ---------------------------------------------------------------------------
// 小部件

/**
 * 把文字放进剪贴板。优先用标准接口；它不可用或被拒绝时（有的内嵌浏览器会这样），
 * 退回到“选中一个看不见的文本框再执行复制”的老办法。
 */
export async function copyText(value: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(value);
    return;
  } catch {
    // 落到下面的老办法。
  }
  const box = document.createElement("textarea");
  box.value = value;
  box.setAttribute("readonly", "");
  box.style.position = "fixed";
  box.style.opacity = "0";
  document.body.appendChild(box);
  const before = document.activeElement;
  try {
    box.select();
    if (!document.execCommand("copy")) throw new Error("copy failed");
  } finally {
    box.remove();
    if (before instanceof HTMLElement) before.focus({ preventScroll: true });
  }
}

export function CopyButton({ value, label }: { value: string; label?: string }) {
  const m = useMessages(uiText);
  const [result, setResult] = useState<{ value: string; ok: boolean } | null>(null);
  useEffect(() => {
    if (!result) return;
    const timeout = setTimeout(() => setResult(null), result.ok ? 1400 : 3200);
    return () => clearTimeout(timeout);
  }, [result]);
  const feedback = result?.value === value ? (result.ok ? m.copied : m.copyFailed) : "";
  const title = feedback || label || m.copy;
  return (
    <button
      type="button"
      onClick={() => void copyText(value).then(() => setResult({ value, ok: true }), () => setResult({ value, ok: false }))}
      aria-label={title}
      title={title}
      className="inline-grid size-7 shrink-0 place-items-center rounded-chip text-fg-2 transition-colors hover:bg-line hover:text-fg"
    >
      {feedback ? (result?.ok ? <Check size={15} className="text-ok" /> : <CircleX size={15} className="text-bad" />) : <Copy size={14} />}
      <span className="sr-only" role="status">{feedback}</span>
    </button>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return <span aria-hidden className={cx("block animate-pulse rounded-chip bg-line", className)} />;
}

export function EmptyState({ title, hint, action }: { title: string; hint?: ReactNode; action?: ReactNode }) {
  return (
    <div className="px-6 py-14 text-center">
      <p className="text-fg">{title}</p>
      {hint && <p className="mx-auto mt-1.5 max-w-md text-sm text-fg-2">{hint}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}

export function ErrorState({ title, detail, onRetry }: { title: string; detail?: string; onRetry?: () => void }) {
  const m = useMessages(uiText);
  return (
    <div role="alert" className="px-6 py-14 text-center">
      <p className="text-fg">{title}</p>
      {detail && <p className="mx-auto mt-1.5 max-w-md text-sm text-fg-2">{detail}</p>}
      {onRetry && (
        <button type="button" onClick={onRetry} className="mt-4 rounded-control border border-line-strong px-3.5 py-1.5 text-sm hover:bg-line">
          {m.reload}
        </button>
      )}
    </div>
  );
}

export function Panel({
  title,
  aside,
  children,
  className,
  flush = false,
}: {
  title?: ReactNode;
  aside?: ReactNode;
  children: ReactNode;
  className?: string;
  /** 内容贴边（放表格时用）。 */
  flush?: boolean;
}) {
  return (
    <section className={cx("min-w-0 rounded-panel border border-line bg-surface shadow-panel", className)}>
      {(title || aside) && (
        <header className="flex min-h-13 items-center justify-between gap-4 border-b border-line px-5 py-3">
          <h2 className="font-medium">{title}</h2>
          {aside && <div className="flex items-center gap-2 text-sm text-fg-2">{aside}</div>}
        </header>
      )}
      <div className={flush ? undefined : "p-5"}>{children}</div>
    </section>
  );
}

/** 详情页的字段列表：左边是名称，右边是值。 */
export function Fields({ children, className }: { children: ReactNode; className?: string }) {
  return <dl className={cx("divide-y divide-line", className)}>{children}</dl>;
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <div className="grid gap-x-6 gap-y-1 px-5 py-3 sm:grid-cols-[9.5rem_1fr]">
      <dt className="text-sm text-fg-2" title={hint}>
        {/* 有解释的标签画一条虚线，提示可以悬停。 */}
        <span className={hint ? "cursor-help underline decoration-dotted decoration-[var(--text-3)] underline-offset-4" : undefined}>{label}</span>
      </dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

export type Tone = "ok" | "warn" | "bad" | "off";

const toneClass: Record<Tone, string> = {
  ok: "text-ok",
  warn: "text-warn",
  bad: "text-bad",
  off: "text-off",
};

export function StatusPill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-sm whitespace-nowrap">
      {/* 出错不能只靠颜色：玫红和品牌的朱红离得不远，所以换成图标。 */}
      {tone === "bad" ? <CircleX aria-hidden size={14} className="text-bad" /> : <span aria-hidden className={cx("size-1.5 rounded-full bg-current", toneClass[tone])} />}
      <span className={tone === "off" ? "text-fg-2" : "text-fg"}>{children}</span>
    </span>
  );
}

/** 单选组只有当前项参与 Tab 顺序，方向键在组内轮换。 */
export function moveRadio(e: KeyboardEvent<HTMLDivElement>) {
  if (e.altKey || e.metaKey || e.ctrlKey || e.nativeEvent.isComposing) return;
  if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End"].includes(e.key)) return;
  const options = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="radio"]:enabled'));
  const index = options.findIndex((button) => button === e.target);
  if (index < 0) return;
  e.preventDefault();
  const delta = e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 1;
  const next = e.key === "Home" ? 0 : e.key === "End" ? options.length - 1 : (index + options.length + delta) % options.length;
  options[next]?.focus();
  if (index !== next) options[next]?.click();
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
  label,
}: {
  options: readonly { value: T; label: string }[];
  value: T;
  onChange: (v: T) => void;
  label: string;
}) {
  return (
    <div role="radiogroup" aria-label={label} onKeyDown={moveRadio} className="inline-flex rounded-control border border-line bg-sunken p-0.5">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={o.value === value}
          tabIndex={o.value === value ? 0 : -1}
          onClick={() => onChange(o.value)}
          className={cx(
            "rounded-[8px] px-3 py-1 text-sm whitespace-nowrap transition-colors",
            o.value === value ? "bg-raised text-fg shadow-panel" : "text-fg-2 hover:text-fg",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function LoadMore({ onClick, loading, hasMore }: { onClick: () => void; loading: boolean; hasMore: boolean }) {
  const m = useMessages(uiText);
  if (!hasMore) return null;
  return (
    <div className="border-t border-line p-3 text-center">
      <button
        type="button"
        onClick={onClick}
        disabled={loading}
        className="rounded-control border border-line px-4 py-1.5 text-sm text-fg-2 transition-colors hover:border-line-strong hover:text-fg disabled:opacity-50"
      >
        {loading ? m.loading : m.loadMore}
      </button>
    </div>
  );
}

/** 进度条，可带一条标线（例如投票权的三分之二）。 */
export function Meter({
  value,
  max,
  mark,
  tone = "fg",
  label,
}: {
  value: number;
  max: number;
  /** 标线的位置，0 到 1。 */
  mark?: number;
  tone?: "fg" | "ok" | "mldsa" | "slhdsa";
  label: string;
}) {
  const pct = max > 0 ? Math.min(100, (value / max) * 100) : 0;
  const fill = { fg: "bg-fg-2", ok: "bg-ok", mldsa: "bg-mldsa", slhdsa: "bg-slhdsa" }[tone];
  return (
    <div
      role="meter"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={max}
      aria-valuenow={value}
      className="relative h-1.5 w-full rounded-full bg-line"
    >
      <div className={cx("h-full rounded-full transition-[width] duration-150", fill)} style={{ width: `${pct}%` }} />
      {mark !== undefined && (
        <span aria-hidden className="absolute -top-1 h-3.5 w-px bg-fg-3" style={{ left: `${mark * 100}%` }} />
      )}
    </div>
  );
}
