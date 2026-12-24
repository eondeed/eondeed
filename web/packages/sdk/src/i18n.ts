// 界面语言。整个页面只有一个当前语言，存在这里；金额、时间这些格式化函数也按它取文字。

export type Lang = "zh" | "en";

let current: Lang = "zh";
const listeners = new Set<() => void>();

export function getLang(): Lang {
  return current;
}

export function setLang(lang: Lang): void {
  if (typeof document !== "undefined") document.documentElement.lang = lang === "zh" ? "zh-CN" : "en";
  if (lang === current) return;
  current = lang;
  for (const l of listeners) l();
}

export function subscribeLang(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** 系统语言是中文就用中文，其余用英文。 */
export function systemLang(languages: readonly string[] = navigator.languages): Lang {
  return languages[0]?.toLowerCase().startsWith("zh") ? "zh" : "en";
}

/** 一份词典。en 的类型取自 zh，漏译一条类型检查就过不去。 */
export interface Dict<T> {
  zh: T;
  en: T;
}

/** 按当前语言取词典里的文字。组件里用 @eondeed/ui 的 useMessages，切换语言时才会重画。 */
export function messages<T>(dict: Dict<T>): T {
  return dict[current];
}

/** 英文的单复数：plural(1, "block") 是 “1 block”，plural(2, "block") 是 “2 blocks”。 */
export function plural(n: number, one: string, many = `${one}s`): string {
  return `${n.toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",")} ${n === 1 ? one : many}`;
}
