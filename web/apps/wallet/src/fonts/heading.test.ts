import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";
import { headingChars } from "./heading-chars";

it("标题字体裁出的字覆盖词典里的全部汉字", () => {
  const have = new Set(readFileSync(join(import.meta.dirname, "heading-chars.txt"), "utf8"));
  expect([...headingChars()].filter((c) => !have.has(c))).toEqual([]);
});
