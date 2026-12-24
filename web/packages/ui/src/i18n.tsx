import { getLang, setLang, subscribeLang, type Dict, type Lang } from "@eondeed/sdk";
import { useSyncExternalStore } from "react";
import { cx } from "./core";

/** 当前界面语言。用了它的组件会在切换语言时重画。 */
export function useLang(): Lang {
  return useSyncExternalStore(subscribeLang, getLang);
}

/** 按当前语言取一份词典。 */
export function useMessages<T>(dict: Dict<T>): T {
  return dict[useLang()];
}

const NAMES: Dict<string> = { zh: "中文", en: "EN" };

/**
 * 中英文切换。两种语言的名字都用它自己的文字写，看不懂当前语言的人也找得到。
 * onBrand 用在朱红底上：白字直接压在朱红上对比不够，所以垫一块墨蓝。
 */
export function LangSwitch({ onChange = setLang, onBrand = false, className }: { onChange?: (lang: Lang) => void; onBrand?: boolean; className?: string }) {
  const lang = useLang();
  return (
    <div role="radiogroup" aria-label="Language / 语言" className={cx("inline-flex items-center gap-0.5 rounded-control text-sm", onBrand && "bg-[#132337] p-1", className)}>
      {(["zh", "en"] as const).map((l) => (
        <button
          key={l}
          type="button"
          role="radio"
          aria-checked={l === lang}
          lang={l === "zh" ? "zh-CN" : "en"}
          onClick={() => onChange(l)}
          className={cx(
            "h-8 rounded-control px-2.5 transition-colors",
            onBrand
              ? l === lang
                ? "bg-white text-[#132337]"
                : "text-white hover:bg-white/10"
              : l === lang
                ? "bg-line text-fg"
                : "text-fg-2 hover:text-fg",
          )}
        >
          {NAMES[l]}
        </button>
      ))}
    </div>
  );
}
