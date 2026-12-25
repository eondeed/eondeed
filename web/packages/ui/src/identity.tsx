import { shortHash, splitHash } from "@eondeed/sdk";
import type { ReactNode } from "react";
import { AppLink, CopyButton, cx } from "./core";

/**
 * 地址头像：由地址的头几个字节决定的 5×5 对称图案。
 * 只用明暗、不用色相：朱红在这套界面里专指品牌和双签。
 */
export function Identicon({ value, size = 20 }: { value: string; size?: number }) {
  const cells: boolean[] = [];
  for (let i = 0; i < 15; i++) {
    cells.push(parseInt(value.slice(i * 2, i * 2 + 2) || "0", 16) % 2 === 0);
  }
  const rects: ReactNode[] = [];
  for (let row = 0; row < 5; row++) {
    for (let col = 0; col < 5; col++) {
      const src = col < 3 ? col : 4 - col;
      if (cells[row * 3 + src]) rects.push(<rect key={`${row}-${col}`} x={col} y={row} width={1.02} height={1.02} />);
    }
  }
  return (
    <svg
      aria-hidden
      width={size}
      height={size}
      viewBox="-1 -1 7 7"
      className="shrink-0 rounded-[5px] bg-line fill-fg-2"
      shapeRendering="crispEdges"
    >
      {rects}
    </svg>
  );
}

export interface HashTextProps {
  value: string;
  /** 站内链接。 */
  href?: string;
  /** 完整显示，每行 48 位。详情页用。 */
  full?: boolean;
  head?: number;
  tail?: number;
  copy?: boolean;
  className?: string;
}

/** 哈希：等宽、中间截断、悬停看全文、可复制。 */
export function HashText({ value, href, full = false, head = 8, tail = 6, copy = true, className }: HashTextProps) {
  const text = full ? (
    <span className="break-all">
      {splitHash(value).map((line, i) => (
        <span key={i} className="sm:block">
          {line}
        </span>
      ))}
    </span>
  ) : (
    shortHash(value, head, tail)
  );
  return (
    <span className={cx("inline-flex min-w-0 items-start gap-1 font-mono text-[0.86em]", className)}>
      {href ? (
        <AppLink href={href} title={value} className="link">
          {text}
        </AppLink>
      ) : (
        <span title={full ? undefined : value}>{text}</span>
      )}
      {copy && <CopyButton value={value} />}
    </span>
  );
}

/** 地址：头像加截断的哈希，可带一个本地标签。 */
export function AddressTag({
  address,
  href,
  label,
  copy = false,
  className,
}: {
  address: string;
  href?: string;
  label?: ReactNode;
  copy?: boolean;
  className?: string;
}) {
  return (
    <span className={cx("inline-flex min-w-0 items-center gap-2", className)}>
      <Identicon value={address} />
      <HashText value={address} href={href} copy={copy} head={6} tail={4} />
      {label && <span className="rounded-chip bg-line px-1.5 py-px text-xs whitespace-nowrap text-fg-2">{label}</span>}
    </span>
  );
}
