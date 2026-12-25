/**
 * 记下用户是不是在用 Tab 键走动，写在 <html data-tabbing> 上，样式据此决定画不画焦点框。
 * 按 Tab 开始，点一下鼠标就结束。
 */
export function trackTabbing(root: HTMLElement = document.documentElement) {
  addEventListener("keydown", (e) => e.key === "Tab" && root.toggleAttribute("data-tabbing", true), true);
  addEventListener("pointerdown", () => root.toggleAttribute("data-tabbing", false), true);
}
