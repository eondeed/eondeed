// 标题字体要包含哪些字：钱包中文词典和共用词典里出现过的全部汉字。
// 标题里会拼进交易类型这类共用文字，所以不单独列标题，整份词典都算上，以后加标题也不会缺字。
import { readFileSync } from "node:fs";
import { join } from "node:path";

const WEB = join(import.meta.dirname, "../../../..");
const SOURCES = ["apps/wallet/src/i18n/zh.tsx", "apps/wallet/src/i18n/receipt.ts", "packages/sdk/src/text.ts", "packages/ui/src/text.ts"];

export function headingChars(): string {
  const text = SOURCES.map((p) => readFileSync(join(WEB, p), "utf8").replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, "")).join("");
  return [...new Set(text)].filter((c) => /\p{Script=Han}|[，。、：（）“”]/u.test(c)).sort().join("");
}
