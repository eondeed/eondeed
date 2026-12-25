import { DEFAULT_LANG, setLang, type Lang } from "@eondeed/sdk";
import { ErrorState, Logo, Skeleton } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { errorText } from "./errors";
import { currentMessages, useM } from "./i18n";
import type { Transport } from "./transport";
import type { AppInfo, Events, HeadEvent, KeyEntry, Settings } from "./types";

export interface Toast {
  id: number;
  tone: "ok" | "bad" | "info";
  text: string;
}

interface Wallet {
  t: Transport;
  info: AppInfo;
  settings: Settings;
  /** 改设置里的几项，其余不动。 */
  saveSettings: (patch: Partial<Settings>) => Promise<void>;
  /** 换界面语言：立刻生效，再存进设置。 */
  changeLang: (lang: Lang) => void;
  /** 本机的全部账户。 */
  accounts: KeyEntry[];
  /** 当前账户：已解锁、正在使用的那一个。 */
  active: KeyEntry | null;
  setActive: (name: string) => void;
  /** 重新读取账户列表（解锁、上锁、新建之后）。 */
  refreshAccounts: () => Promise<KeyEntry[]>;
  lockAll: () => Promise<void>;
  /** 最近一次链头通知。 */
  head: HeadEvent | null;
  /** 隐藏金额。 */
  hidden: boolean;
  toggleHidden: () => void;
  toast: (tone: Toast["tone"], text: string) => void;
  toasts: Toast[];
  /** 订阅后台通知。 */
  on: <E extends keyof Events>(event: E, handler: (data: Events[E]) => void) => () => void;
  /** 后台进程是否已经退出。 */
  dead: boolean;
}

const Ctx = createContext<Wallet | null>(null);

export function useWallet(): Wallet {
  const w = useContext(Ctx);
  if (!w) throw new Error("WalletProvider 还没有挂上");
  return w;
}

/** 当前账户。只在进了主界面之后用，那时一定有。 */
export function useActive(): KeyEntry {
  const { active } = useWallet();
  if (!active) throw new Error("没有当前账户");
  return active;
}

const ACTIVE_KEY = "eondeed.wallet.active";
const HIDDEN_KEY = "eondeed.wallet.hidden";

export function WalletProvider({ t, info, children }: { t: Transport; info: AppInfo; children: ReactNode }) {
  const m = useM();
  const qc = useQueryClient();
  const [settings, setSettings] = useState(info.settings);
  const [head, setHead] = useState<HeadEvent | null>(null);
  const [hidden, setHidden] = useState(() => localStorage.getItem(HIDDEN_KEY) === "1");
  const [activeName, setActiveName] = useState(() => localStorage.getItem(ACTIVE_KEY) ?? "");
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [dead, setDead] = useState(false);
  const listeners = useRef(new Set<(event: string, data: unknown) => void>());

  const keys = useQuery({ queryKey: ["keys"], queryFn: () => t.call("keys.list"), staleTime: Infinity });
  const accounts = useMemo(() => keys.data ?? [], [keys.data]);
  const active = accounts.find((a) => a.name === activeName && a.unlocked) ?? null;

  const toast = useCallback((tone: Toast["tone"], text: string) => {
    const id = Date.now() + Math.random();
    setToasts((list) => [...list.slice(-3), { id, tone, text }]);
    setTimeout(() => setToasts((list) => list.filter((x) => x.id !== id)), 5200);
  }, []);

  const refreshAccounts = useCallback(async () => {
    const list = await t.call("keys.list");
    qc.setQueryData(["keys"], list);
    return list;
  }, [t, qc]);

  const setActive = useCallback((name: string) => {
    localStorage.setItem(ACTIVE_KEY, name);
    setActiveName(name);
  }, []);

  // 锁定结果来自后台。立即撤下受保护的页面，无需等待第二次读取账户。
  const markLocked = useCallback((names: string[]) => {
    qc.setQueryData<KeyEntry[]>(["keys"], (list) =>
      list?.map((a) => names.includes(a.name) ? { ...a, unlocked: false } : a),
    );
  }, [qc]);
  const lockAll = useCallback(async () => {
    const { names } = await t.call("session.lock", {});
    markLocked(names);
  }, [t, markLocked]);

  // 连着改两项设置时，第二次要在第一次的结果上改，所以最新的值另存一份。
  const latest = useRef(info.settings);
  const saveSettings = useCallback(
    async (patch: Partial<Settings>) => {
      latest.current = { ...latest.current, ...patch };
      const saved = await t.call("settings.set", latest.current);
      setSettings(saved);
      // 换了节点地址，链上的数据都要重取。
      if (patch.rpc_url !== undefined) void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== "keys" });
    },
    [t, qc],
  );

  const changeLang = useCallback(
    (lang: Lang) => {
      setLang(lang);
      saveSettings({ lang }).catch((e) => toast("bad", errorText(e)));
    },
    [saveSettings, toast],
  );

  useEffect(
    () =>
      t.subscribe((event, data) => {
        for (const l of listeners.current) l(event, data);
        switch (event) {
          case "chain.head":
            setHead(data as HeadEvent);
            void qc.invalidateQueries({ queryKey: ["account"] });
            break;
          case "tx.confirmed":
          case "tx.timeout":
            for (const key of ["account", "assets", "asset", "history", "activity"]) {
              void qc.invalidateQueries({ queryKey: [key] });
            }
            break;
          case "session.locked":
            markLocked((data as Events["session.locked"]).names);
            toast("info", currentMessages().nav.autoLocked);
            break;
          case "backend.exit":
            setDead(true);
            break;
        }
      }),
    [t, qc, markLocked, toast],
  );

  // 有操作就告诉后台，推迟自动上锁。一分钟最多说一次。
  useEffect(() => {
    let last = 0;
    const touch = () => {
      if (Date.now() - last < 60_000) return;
      last = Date.now();
      void t.call("session.touch").catch(() => undefined);
    };
    window.addEventListener("pointerdown", touch);
    window.addEventListener("keydown", touch);
    return () => {
      window.removeEventListener("pointerdown", touch);
      window.removeEventListener("keydown", touch);
    };
  }, [t]);

  useEffect(() => {
    document.documentElement.dataset.theme = settings.theme;
  }, [settings.theme]);
  useEffect(() => setLang(settings.lang || DEFAULT_LANG), [settings.lang]);

  const on = useCallback<Wallet["on"]>((event, handler) => {
    const l = (e: string, data: unknown) => {
      if (e === event) (handler as (d: unknown) => void)(data);
    };
    listeners.current.add(l);
    return () => listeners.current.delete(l);
  }, []);

  const toggleHidden = useCallback(() => {
    setHidden((v) => {
      localStorage.setItem(HIDDEN_KEY, v ? "0" : "1");
      return !v;
    });
  }, []);

  const value: Wallet = {
    t, info, settings, saveSettings, changeLang, accounts, active, setActive, refreshAccounts, lockAll,
    head, hidden, toggleHidden, toast, toasts, on, dead,
  };
  if (!keys.data) {
    return (
      <main className="grid h-full place-items-center p-8">
        <div data-tauri-drag-region className="absolute inset-x-0 top-0 h-11" />
        <div className="flex max-w-lg flex-col items-center">
          <Logo height={38} />
          {keys.isError ? (
            <ErrorState title={m.gate.accountsError} detail={errorText(keys.error)} onRetry={() => void keys.refetch()} />
          ) : (
            <Skeleton className="mt-5 h-1 w-40" />
          )}
        </div>
      </main>
    );
  }
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}
