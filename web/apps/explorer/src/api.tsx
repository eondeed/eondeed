import { createHttpApi, type Api, type BlockRow } from "@eondeed/sdk";
import { useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";

/** 是否在用演示数据。用 VITE_MOCK=1 启动时为真。 */
export const MOCK = import.meta.env.VITE_MOCK === "1";

export async function loadApi(): Promise<Api> {
  if (MOCK) {
    const { createMockApi } = await import("@eondeed/sdk/mock");
    return createMockApi();
  }
  return createHttpApi(import.meta.env.VITE_API_BASE ?? "");
}

const ApiContext = createContext<Api | null>(null);

export function useApi(): Api {
  const api = useContext(ApiContext);
  if (!api) throw new Error("ApiProvider 还没有挂上");
  return api;
}

interface Live {
  /** 推送连接是否通着。 */
  connected: boolean;
  /** 最近收到的一个区块。 */
  latest: BlockRow | null;
}

const LiveContext = createContext<Live>({ connected: false, latest: null });

export const useLive = () => useContext(LiveContext);

// 已确认的区块和交易不会再变，不需要跟着新区块刷新。
const IMMUTABLE = new Set(["block", "tx"]);

/**
 * 提供数据接口，并订阅新区块：每来一个块，让页面上正在显示的查询重新取数。
 * 链被重置时把缓存全部作废。
 */
export function ApiProvider({ api, children }: { api: Api; children: ReactNode }) {
  const qc = useQueryClient();
  const [live, setLive] = useState<Live>({ connected: false, latest: null });

  useEffect(
    () =>
      api.subscribe({
        onStatus: (connected) => setLive((l) => ({ ...l, connected })),
        onBlock: (latest) => {
          setLive({ connected: true, latest });
          void qc.invalidateQueries({ predicate: (q) => !IMMUTABLE.has(String(q.queryKey[0])) });
        },
        onReset: () => {
          setLive((l) => ({ ...l, latest: null }));
          void qc.invalidateQueries();
        },
      }),
    [api, qc],
  );

  return (
    <ApiContext.Provider value={api}>
      <LiveContext.Provider value={live}>{children}</LiveContext.Provider>
    </ApiContext.Provider>
  );
}

/** 每秒更新一次的当前时间，用来显示“几秒前”。 */
export function useNow(everyMs = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(t);
  }, [everyMs]);
  return now;
}
