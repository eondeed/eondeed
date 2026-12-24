import "@eondeed/ui/fonts";
import "./index.css";

import type { Api } from "@eondeed/sdk";
import { LinkProvider, type LinkProps } from "@eondeed/ui";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Link } from "react-router";
import { ApiProvider, loadApi } from "./api";
import { App } from "./App";
import { initLang } from "./i18n";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // 新区块到来时由推送触发刷新，平时不需要定时重取。
      staleTime: 30_000,
      refetchOnWindowFocus: false,
      retry: (count, err) => count < 2 && !(err as { notFound?: boolean }).notFound,
    },
  },
});

// 组件库里的站内链接交给路由库渲染。
function RouterLink({ href, ...rest }: LinkProps) {
  return <Link to={href} {...rest} />;
}

export function Root({ api }: { api: Api }) {
  return (
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <LinkProvider value={RouterLink}>
            <ApiProvider api={api}>
              <App />
            </ApiProvider>
          </LinkProvider>
        </BrowserRouter>
      </QueryClientProvider>
    </StrictMode>
  );
}

initLang();
void loadApi().then((api) => {
  createRoot(document.getElementById("root") as HTMLElement).render(<Root api={api} />);
});
