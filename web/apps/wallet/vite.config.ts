import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// 钱包界面跑在 Tauri 的 WebView 里，开发时由 `pnpm tauri dev` 连到这个端口。
// 没有 Tauri 时用 `pnpm dev:mock`：在普通浏览器里打开，后台换成假的。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  clearScreen: false,
  server: {
    port: 5174,
    strictPort: true,
    watch: { ignored: ["**/src-tauri/**"] },
  },
  build: { target: "es2022" },
});
