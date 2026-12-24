import { formatBytes, sigAlg, sigAlgRole, tierLabel, txTypeLabel, type Tier, type TxType } from "@eondeed/sdk";
import { ArrowLeftRight, CircleCheckBig, KeyRound, Send, Stamp, type LucideIcon } from "lucide-react";
import { cx } from "./core";
import { useLang, useMessages } from "./i18n";
import { uiText } from "./text";

const algColor: Record<string, string> = {
  "ML-DSA-44": "text-mldsa",
  "SLH-DSA-SHA2-128s": "text-slhdsa",
};

const algFill: Record<string, string> = {
  "ML-DSA-44": "bg-mldsa",
  "SLH-DSA-SHA2-128s": "bg-slhdsa",
};

/**
 * 签名等级徽章。一个方框是一份签名：单签只有 ML-DSA-44 的墨蓝灰方框，
 * 双签再盖上一枚朱红的印，那是 SLH-DSA 签名。
 */
export function TierBadge({ tier, className }: { tier: Tier; className?: string }) {
  useLang();
  const dual = tier === "dual";
  return (
    <span
      className={cx(
        "inline-flex items-center gap-1.5 rounded-chip border px-1.5 py-0.5 text-xs font-medium whitespace-nowrap",
        dual ? "border-slhdsa/40 bg-slhdsa/10 text-brand-text" : "border-mldsa/35 bg-mldsa/8 text-mldsa",
        className,
      )}
    >
      <svg aria-hidden width={dual ? 17 : 11} height={11} viewBox={dual ? "0 0 17 11" : "0 0 11 11"} fill="none">
        <rect x={1} y={1} width={9} height={9} rx={2} strokeWidth={1.6} className="stroke-mldsa" />
        {dual && <rect x={6.5} y={0.5} width={10} height={10} rx={2.4} className="fill-slhdsa" />}
      </svg>
      {tierLabel(tier)}
    </span>
  );
}

/** 一种签名算法：色点、名称、签名长度。 */
export function SigAlgChip({ alg, showBytes = true }: { alg: string; showBytes?: boolean }) {
  useLang();
  const info = sigAlg(alg);
  return (
    <span className="inline-flex items-baseline gap-1.5 text-sm whitespace-nowrap" title={sigAlgRole(alg) || undefined}>
      <span aria-hidden className={cx("size-2 translate-y-[-1px] rounded-full bg-current", algColor[alg] ?? "text-fg-3")} />
      <span>{info.short}</span>
      {showBytes && info.sigBytes > 0 && <span className="num text-fg-3">{formatBytes(info.sigBytes)}</span>}
    </span>
  );
}

export function SigAlgList({ algs, showBytes }: { algs: string[]; showBytes?: boolean }) {
  return (
    <span className="inline-flex flex-wrap gap-x-3 gap-y-1">
      {algs.map((a) => (
        <SigAlgChip key={a} alg={a} showBytes={showBytes} />
      ))}
    </span>
  );
}

/**
 * 按比例画出一笔交易的字节构成：正文、ML-DSA-44 签名、SLH-DSA 签名。
 * 给了 max 时整条的长度也按比例缩放，多笔交易上下对比时一眼能看出谁大。
 */
export function SizeBar({
  size,
  sigAlgs,
  max,
  className,
}: {
  size: number;
  sigAlgs: string[];
  max?: number;
  className?: string;
}) {
  const m = useMessages(uiText);
  const sigs = sigAlgs.map((a) => ({ alg: a, bytes: sigAlg(a).sigBytes }));
  const body = Math.max(0, size - sigs.reduce((n, s) => n + s.bytes, 0));
  const width = max ? Math.max(4, Math.min(100, (size / max) * 100)) : 100;
  const parts = [`${m.body} ${formatBytes(body)}`, ...sigs.map((s) => `${m.sigOf(sigAlg(s.alg).short)} ${formatBytes(s.bytes)}`)];
  return (
    <span
      role="img"
      aria-label={m.sizeTotal(size, parts)}
      title={parts.join("\n")}
      className={cx("block h-1.5 overflow-hidden rounded-full bg-line", className)}
    >
      <span className="flex h-full gap-px" style={{ width: `${width}%` }}>
        <span className="bg-body-bytes" style={{ flexGrow: body }} />
        {sigs.map((s) => (
          <span key={s.alg} className={algFill[s.alg] ?? "bg-fg-3"} style={{ flexGrow: s.bytes }} />
        ))}
      </span>
    </span>
  );
}

/** 字节构成图的图例。 */
export function SizeLegend({ className }: { className?: string }) {
  const m = useMessages(uiText);
  const items = [
    { fill: "bg-body-bytes", label: m.body },
    { fill: "bg-mldsa", label: m.sigOf("ML-DSA-44") },
    { fill: "bg-slhdsa", label: m.sigOf("SLH-DSA") },
  ];
  return (
    <ul className={cx("flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-2", className)}>
      {items.map((i) => (
        <li key={i.label} className="inline-flex items-center gap-1.5">
          <span aria-hidden className={cx("size-2 rounded-[2px]", i.fill)} />
          {i.label}
        </li>
      ))}
    </ul>
  );
}

const typeIcon: Record<TxType, LucideIcon> = {
  REGISTER: KeyRound,
  PAY: ArrowLeftRight,
  ISSUE: Stamp,
  TRANSFER: Send,
  REDEEM: CircleCheckBig,
};

export function TxTypeTag({ type }: { type: TxType }) {
  useLang();
  const Icon = typeIcon[type] ?? ArrowLeftRight;
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <Icon aria-hidden size={14} className="text-fg-3" />
      {txTypeLabel(type)}
    </span>
  );
}
