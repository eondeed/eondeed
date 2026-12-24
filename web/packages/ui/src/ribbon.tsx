import { formatInt, sigAlg, type BlockRow } from "@eondeed/sdk";
import { AppLink, cx } from "./core";
import { useMessages } from "./i18n";
import { uiText } from "./text";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

/**
 * 区块带：最近的区块从左到右排开，最新的在最右边。
 * 每根柱子的高度是这个区块里交易的字节数，颜色按字节的用途分：
 * 交易正文、ML-DSA-44 签名、SLH-DSA 签名。双签交易多出来的朱红一眼可见。
 */
export function BlockRibbon({
  blocks,
  hrefOf,
  height = 132,
  className,
}: {
  /** 按高度从低到高。 */
  blocks: BlockRow[];
  hrefOf: (height: number) => string;
  height?: number;
  className?: string;
}) {
  const m = useMessages(uiText);
  // 纵轴上限取窗口内最大的区块，但不低于一笔双签交易的大小，
  // 免得只有几笔小交易时柱子也顶到天。
  const floor = 2 * (sigAlg(ML).sigBytes + sigAlg(SLH).sigBytes);
  const max = Math.max(floor, ...blocks.map((b) => b.tx_bytes));
  return (
    <div className={cx("flex items-end justify-end gap-[3px] overflow-hidden", className)} style={{ height }}>
      {blocks.map((b, i) => {
        const ml = b.sig_bytes[ML] ?? 0;
        const slh = b.sig_bytes[SLH] ?? 0;
        const body = Math.max(0, b.tx_bytes - ml - slh);
        const h = b.tx_bytes > 0 ? Math.max(6, (b.tx_bytes / max) * height) : 2;
        const label =
          b.tx_count === 0
            ? m.emptyBlock(formatInt(b.height))
            : m.block(formatInt(b.height), b.tx_count, b.tx_bytes);
        return (
          <AppLink
            key={b.height}
            href={hrefOf(b.height)}
            title={label}
            aria-label={label}
            className={cx(
              "group flex w-2.5 shrink-0 flex-col-reverse overflow-hidden rounded-[3px] transition-opacity hover:opacity-70",
              b.tx_count === 0 && "bg-line-strong",
              i === blocks.length - 1 && "animate-block-in",
            )}
          >
            <span className="flex flex-col-reverse" style={{ height: h }}>
              {b.tx_count > 0 && (
                <>
                  <span className="bg-body-bytes" style={{ flexGrow: body }} />
                  <span className="bg-mldsa" style={{ flexGrow: ml }} />
                  <span className="bg-slhdsa" style={{ flexGrow: slh }} />
                </>
              )}
            </span>
          </AppLink>
        );
      })}
    </div>
  );
}
