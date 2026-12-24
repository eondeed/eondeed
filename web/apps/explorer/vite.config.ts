import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// 开发时把 /api 转给本机的 rwascan。地址可用 RWASCAN_URL 改。
// 没有节点时用 VITE_MOCK=1 启动，页面改用浏览器里生成的演示数据。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": { target: process.env.RWASCAN_URL ?? "http://127.0.0.1:8088", changeOrigin: true },
    },
  },
});
