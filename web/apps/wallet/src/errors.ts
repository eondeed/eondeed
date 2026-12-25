import { getLang } from "@eondeed/sdk";
import type { WalletError } from "./types";

/** 后台的错误，按当前语言取说明。 */
export function errorText(e: unknown): string {
  const err = e as Partial<WalletError>;
  return (getLang() === "en" && err?.messageEn) || err?.message || String(e);
}

/** 后台记下来的一段说明，中英文各一份。没有英文时显示原文。 */
export function pickText(zh: string | undefined, en: string | undefined): string {
  return (getLang() === "en" && en) || zh || "";
}
