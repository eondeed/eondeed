// 版面的几块基本结构，样式在 index.css。
import { apiErrorText } from "@eondeed/sdk";
import { cx, Skeleton } from "@eondeed/ui";
import type { ReactNode } from "react";
import { useM } from "./i18n";

/** 页面标题：左边是大标题和一句说明，右边放筛选或翻页。 */
export function PageTitle({ title, sub, aside }: { title: ReactNode; sub?: ReactNode; aside?: ReactNode }) {
  return (
    <div className="page-head">
      <div className="min-w-0">
        <h1 className="heading t-1">{title}</h1>
        {sub && <p className="lede mt-3">{sub}</p>}
      </div>
      {aside && <div className="page-aside">{aside}</div>}
    </div>
  );
}

/** 页面里的一段。band 换一层底色铺到屏幕两边；flush 时最后一样东西贴着段落的底边。 */
export function Section({
  title,
  aside,
  tone = "ink",
  flush = false,
  children,
}: {
  title?: ReactNode;
  aside?: ReactNode;
  tone?: "ink" | "band";
  flush?: boolean;
  children: ReactNode;
}) {
  return (
    <section className={cx("section", tone === "band" && "section-band", flush && "section-flush")}>
      {(title || aside) && (
        <header className="section-head">
          {title && <h2 className="heading t-2">{title}</h2>}
          {aside && <div className="text-fg-2">{aside}</div>}
        </header>
      )}
      {children}
    </section>
  );
}

/** 详情页的字段列表。 */
export function Fields({ children }: { children: ReactNode }) {
  return <dl className="fields">{children}</dl>;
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

/** 一个数字和它的名称。 */
export function Stat({ label, value, note }: { label: ReactNode; value?: ReactNode; note?: ReactNode }) {
  return (
    <div>
      <dt className="text-fg-2">{label}</dt>
      <dd className="mt-0.5">
        {value ? <span className="num heading t-3 whitespace-nowrap">{value}</span> : <Skeleton className="h-8 w-28" />}
        {note && <span className="num mt-0.5 block text-sm text-fg-2">{note}</span>}
      </dd>
    </div>
  );
}

/** 没有内容时的说明。page 用在整页都没有东西可看的时候，字大一档，并当作这一页的标题。 */
export function Empty({ title, hint, action, page = false }: { title: string; hint?: ReactNode; action?: ReactNode; page?: boolean }) {
  const Title = page ? "h1" : "p";
  return (
    <div className={page ? "py-10" : "py-6"}>
      <Title className={cx("heading", page ? "t-1" : "t-3")}>{title}</Title>
      {hint && <p className="lede mt-3">{hint}</p>}
      {action && <div className="mt-6">{action}</div>}
    </div>
  );
}

export function Failed({ title, error, onRetry, page = false }: { title: string; error: unknown; onRetry: () => void; page?: boolean }) {
  const m = useM().common;
  return (
    <div role="alert">
      <Empty
        page={page}
        title={title}
        hint={apiErrorText(error)}
        action={
          <button type="button" onClick={onRetry} className="button">
            {m.reload}
          </button>
        }
      />
    </div>
  );
}

/** 详情页还没取到数据时占位。 */
export function Loading() {
  return (
    <div className="section" aria-busy>
      <Skeleton className="h-14 w-72 max-w-full" />
      <Skeleton className="mt-10 h-80 w-full" />
    </div>
  );
}

const FILL: Record<string, string> = { "ML-DSA-44": "bg-mldsa", "SLH-DSA-SHA2-128s": "bg-slhdsa" };

export interface BytesPart {
  /** 签名算法；正文不写。 */
  alg?: string;
  label: string;
  bytes: number;
  note: ReactNode;
}

/**
 * 字节的去向：图例在上，下面一条按比例铺满屏幕宽度，和官网“必须双签”那一屏同一种画法。
 * 放在 flush 的段落末尾用。
 */
export function BytesBar({ parts, label }: { parts: BytesPart[]; label: string }) {
  return (
    <>
      <dl className="bytes-legend mt-3">
        {parts.map((p) => (
          <div key={p.label}>
            <dt className="flex items-center gap-2 text-fg-2">
              <span aria-hidden className={cx("size-3 shrink-0 rounded-[3px]", p.alg ? (FILL[p.alg] ?? "bg-fg-3") : "bg-body-bytes")} />
              {p.label}
            </dt>
            <dd className="num pl-5 font-semibold">{p.note}</dd>
          </div>
        ))}
      </dl>
      <div role="img" aria-label={label} className="bytes-bar -mx-(--pad)">
        {parts.map((p) => (
          <span key={p.label} className={p.alg ? (FILL[p.alg] ?? "bg-fg-3") : "bg-body-bytes"} style={{ flexGrow: p.bytes }} />
        ))}
      </div>
    </>
  );
}

