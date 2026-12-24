import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

const WEB = join(import.meta.dirname, "../../..");
const ROOTS = ["apps/explorer/src", "apps/wallet/src", "packages/sdk/src", "packages/ui/src"];

// 词典、演示数据和测试里可以有中文。
const SKIP = /(\/i18n\/|\/text\.ts$|\/mock\.ts$|\.test\.tsx?$)/;
// 两种语言下都照原样显示的名字。
const NAMES = ["中文", "Language / 语言", "EonDeed 恒契链", "MSE25263050046 陶莉"];

function stripComments(code: string): string {
  return code.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, "")).replace(/(^|\s)\/\/.*$/gm, "$1");
}

describe("界面文字都在词典里", () => {
  it("词典之外的源码没有中文", () => {
    const found: string[] = [];
    let files = 0;
    for (const root of ROOTS) {
      for (const name of readdirSync(join(WEB, root), { recursive: true, encoding: "utf8" })) {
        const path = join(WEB, root, name);
        if (!/\.tsx?$/.test(name) || SKIP.test(path)) continue;
        files++;
        stripComments(readFileSync(path, "utf8"))
          .split("\n")
          .forEach((line, i) => {
            // 给开发者看的内部断言，不会显示在界面上。
            if (line.includes("throw new Error(")) return;
            const rest = NAMES.reduce((s, n) => s.replace(n, ""), line);
            if (/\p{Script=Han}/u.test(rest)) found.push(`${relative(WEB, path)}:${i + 1}  ${line.trim()}`);
          });
      }
    }
    expect(files).toBeGreaterThan(30);
    expect(found).toEqual([]);
  });
});
