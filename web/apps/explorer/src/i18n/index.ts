import { messages, setLang, systemLang, type Dict, type Lang } from "@eondeed/sdk";
import { useMessages } from "@eondeed/ui";
import { en } from "./en";
import { zh, type Messages } from "./zh";

const dict: Dict<Messages> = { zh, en };

/** 浏览器界面的文字，跟着当前语言走。 */
export function useM(): Messages {
  return useMessages(dict);
}

/** 组件之外取文字用。 */
export function currentMessages(): Messages {
  return messages(dict);
}

const LANG_KEY = "eondeed.lang";

/** 首次渲染之前定语言：选过就用选的，没选过跟随系统。 */
export function initLang(): void {
  const saved = localStorage.getItem(LANG_KEY);
  setLang(saved === "zh" || saved === "en" ? saved : systemLang());
}

export function chooseLang(lang: Lang): void {
  localStorage.setItem(LANG_KEY, lang);
  setLang(lang);
}
