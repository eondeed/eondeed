import { getLang, setLang, subscribeLang, type Dict, type Lang } from "@eondeed/sdk";
import { useSyncExternalStore } from "react";
import { cx, moveRadio } from "./core";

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
 */
export function LangSwitch({ onChange = setLang, className }: { onChange?: (lang: Lang) => void; className?: string }) {
  const lang = useLang();
  return (
    <div role="radiogroup" aria-label="Language / 语言" onKeyDown={moveRadio} className={cx("inline-flex items-center gap-0.5 rounded-control text-sm", className)}>
      {(["zh", "en"] as const).map((l) => (
        <button
          key={l}
          type="button"
          role="radio"
          aria-checked={l === lang}
          tabIndex={l === lang ? 0 : -1}
          lang={l === "zh" ? "zh-CN" : "en"}
          onClick={() => l !== lang && onChange(l)}
          className={cx(
            "h-8 rounded-control px-2.5 transition-colors",
            l === lang ? "bg-line text-fg" : "text-fg-2 hover:text-fg",
          )}
        >
          {NAMES[l]}
        </button>
      ))}
    </div>
  );
}
