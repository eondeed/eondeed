// 欢迎页右侧的动画：一叠斜放的仓单。新的一张落下来，签字（ML-DSA，墨蓝），
// 盖章（SLH-DSA，朱红），然后整叠下沉一层，等下一张。
// 朱印的左右两半合拢再压下，取自 logo 的本意：契印合符。
// 动画本身都在 index.css（.receipt-*），这里只管什么时候添一张。
import { SEAL_HALVES } from "@eondeed/ui";
import { useEffect, useState, type CSSProperties } from "react";
import { useM } from "./i18n";

/** 同时看得见的张数。最下面还有一张正在淡出。 */
const VISIBLE = 5;
/** 两张之间隔多久。一张落下、签字、盖章用 5 秒，余下的时间停着不动。 */
const EVERY_MS = 7000;
const FIRST_MS = 1200;
/** 每一层被底色盖住多少：越往下越淡，最后和背景融为一体。 */
const VEIL = [0, 0.38, 0.6, 0.76, 0.88, 1];

export function ReceiptStack() {
  const m = useM().gate.scene;
  // 最上面那张的序号。开始时就有一叠，最上面的一张已经签好盖好。
  const [top, setTop] = useState(VISIBLE - 1);

  useEffect(() => {
    // 系统设了减少动态效果，就停在第一幅画面。
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    let timer = 0;
    const next = (ms: number) => {
      timer = window.setTimeout(() => {
        if (!document.hidden) setTop((n) => n + 1);
        next(EVERY_MS);
      }, ms);
    };
    next(FIRST_MS);
    return () => clearTimeout(timer);
  }, []);

  const ids = Array.from({ length: VISIBLE + 1 }, (_, i) => top - VISIBLE + i);
  return (
    <div aria-hidden className="receipt-scene">
      <div className="receipt-stack">
        {ids.map((id) => {
          const depth = top - id;
          const goods = m.goods[((id % m.goods.length) + m.goods.length) % m.goods.length]!;
          return (
            <div
              key={id}
              className={id >= VISIBLE ? "receipt-layer receipt-new" : "receipt-layer"}
              style={{ "--depth": depth, "--veil": VEIL[depth], opacity: depth === VISIBLE ? 0 : 1 } as CSSProperties}
            >
              <div className="receipt-shadow" />
              <div className="receipt">
                <p className="receipt-title">{m.title}</p>
                <dl>
                  {m.fields.map((f, i) => (
                    <div key={f}>
                      <dt>{f}</dt>
                      <dd>{goods[i]}</dd>
                    </div>
                  ))}
                </dl>
                <svg className="receipt-sign" viewBox="0 0 160 60">
                  <path pathLength={1} d="M6 42C18 14 30 6 32 14S14 50 24 48S44 24 50 24S44 44 54 42S66 26 72 26S68 44 78 40S92 8 98 10S82 50 94 48S112 30 118 32S116 44 126 42S144 34 154 30" />
                </svg>
                <div className="receipt-seal">
                  {SEAL_HALVES.map((d, i) => (
                    <svg key={i} viewBox="0 0 112 100" className={i === 0 ? "receipt-half-e" : "receipt-half-d"}>
                      <path d={d} />
                    </svg>
                  ))}
                </div>
                <div className="receipt-veil" />
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
