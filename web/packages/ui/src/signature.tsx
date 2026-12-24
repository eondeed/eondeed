import { formatBytes, sigAlg, TIER_LABEL, TX_TYPE_LABEL, type Tier, type TxType } from "@eondeed/sdk";
import { ArrowLeftRight, CircleCheckBig, KeyRound, Send, Stamp, type LucideIcon } from "lucide-react";
import { cx } from "./core";

const algColor: Record<string, string> = {
  "ML-DSA-44": "text-mldsa",
  "SLH-DSA-SHA2-128s": "text-slhdsa",
};

const algFill: Record<string, string> = {
  "ML-DSA-44": "bg-mldsa",
  "SLH-DSA-SHA2-128s": "bg-slhdsa",
};

/**
 * 签名等级徽章。一个环是一份签名：单签只有 ML-DSA-44 的青色环，
 * 双签再扣上一个 SLH-DSA 的靛蓝环。
 */
export function TierBadge({ tier, className }: { tier: Tier; className?: string }) {
  const dual = tier === "dual";
  return (
    <span
      className={cx(
        "inline-flex items-center gap-1.5 rounded-chip border px-1.5 py-0.5 text-xs font-medium whitespace-nowrap",
        dual ? "border-slhdsa/35 bg-slhdsa/10" : "border-mldsa/30 bg-mldsa/8",
        className,
      )}
    >
      <svg aria-hidden width={dual ? 21 : 13} height={13} viewBox={dual ? "0 0 21 13" : "0 0 13 13"} fill="none" strokeWidth={1.8}>
        <circle cx={6.5} cy={6.5} r={4.6} className="stroke-mldsa" />
        {dual && <circle cx={14.5} cy={6.5} r={4.6} className="stroke-slhdsa" />}
      </svg>
      <span className={dual ? "tier-gradient-text" : "text-mldsa"}>{TIER_LABEL[tier]}</span>
    </span>
  );
}

/** 一种签名算法：色点、名称、签名长度。 */
export function SigAlgChip({ alg, showBytes = true }: { alg: string; showBytes?: boolean }) {
  const info = sigAlg(alg);
  return (
    <span className="inline-flex items-baseline gap-1.5 text-sm whitespace-nowrap" title={info.role || undefined}>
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
  const sigs = sigAlgs.map((a) => ({ alg: a, bytes: sigAlg(a).sigBytes }));
  const body = Math.max(0, size - sigs.reduce((n, s) => n + s.bytes, 0));
  const width = max ? Math.max(4, Math.min(100, (size / max) * 100)) : 100;
  const parts = [`正文 ${formatBytes(body)}`, ...sigs.map((s) => `${sigAlg(s.alg).short} 签名 ${formatBytes(s.bytes)}`)];
  return (
    <span
      role="img"
      aria-label={`共 ${formatBytes(size)}：${parts.join("，")}`}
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
  const items = [
    { fill: "bg-body-bytes", label: "交易正文" },
    { fill: "bg-mldsa", label: "ML-DSA-44 签名" },
    { fill: "bg-slhdsa", label: "SLH-DSA 签名" },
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
  const Icon = typeIcon[type] ?? ArrowLeftRight;
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <Icon aria-hidden size={14} className="text-fg-3" />
      {TX_TYPE_LABEL[type] ?? type}
    </span>
  );
}
