import "@eondeed/ui/fonts";
import "./index.css";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { HashRouter } from "react-router";
import { App, Fatal } from "./App";
import { WalletProvider } from "./store";
import { createTauriTransport, isTauri, type Transport } from "./transport";
import type { AppInfo } from "./types";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // 链上的数据由后台的通知触发刷新，平时不定时重取。
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: 1,
    },
  },
});

const root = createRoot(document.getElementById("root") as HTMLElement);

async function boot() {
  let t: Transport;
  if (isTauri()) {
    t = await createTauriTransport();
  } else if (import.meta.env.VITE_MOCK === "1") {
    // 演示时在地址后面加 ?fresh，可以看第一次打开钱包的引导。
    t = (await import("./mock")).createMockTransport({ fresh: new URLSearchParams(location.search).has("fresh") });
  } else {
    root.render(<Fatal title="请在钱包应用里打开" detail="这个页面是钱包的界面，要由 EonDeed 钱包应用加载。只想看界面的话，用 pnpm dev:mock 启动演示。" />);
    return;
  }
  let info: AppInfo;
  try {
    info = await t.call("app.info");
  } catch (e) {
    root.render(<Fatal title="钱包后台没有启动" detail={e instanceof Error ? e.message : String(e)} />);
    return;
  }
  document.documentElement.dataset.theme = info.settings.theme;
  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <HashRouter>
          <WalletProvider t={t} info={info}>
            <App />
          </WalletProvider>
        </HashRouter>
      </QueryClientProvider>
    </StrictMode>,
  );
}

void boot();
