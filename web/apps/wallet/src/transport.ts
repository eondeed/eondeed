import { WalletError, type Events, type Method, type Methods } from "./types";

export type EventHandler = <E extends keyof Events>(event: E, data: Events[E]) => void;

export interface SendOptions {
  /** 请求在后台的编号确定后调用。tx.progress 通知里带着同一个编号。 */
  onRequestId?: (id: number) => void;
}

/**
 * 界面和钱包后台之间的通道。
 * 正式的实现走 Tauri 的 IPC，由外壳转给 `rwa serve --stdio`；
 * 演示用的实现在浏览器里假装一个后台。
 */
export interface Transport {
  readonly kind: "tauri" | "mock";
  call<M extends Method>(method: M, params?: Methods[M][0], opts?: SendOptions): Promise<Methods[M][1]>;
  subscribe(handler: EventHandler): () => void;
  /** 让用户选一个保存位置。取消时返回 null。 */
  pickSavePath(defaultName: string): Promise<string | null>;
  /** 让用户选一个已有的文件。取消时返回 null。 */
  pickOpenPath(title: string): Promise<string | null>;
  /** 让用户选几个文件，什么类型都行。取消时返回空的列表。 */
  pickOpenPaths(title: string): Promise<string[]>;
  /** 让用户选一个文件夹。取消时返回 null。 */
  pickFolder(title: string): Promise<string | null>;
  /** 用系统浏览器打开一个网址。 */
  openExternal(url: string): Promise<void>;
}

function toWalletError(e: unknown): WalletError {
  if (e instanceof WalletError) return e;
  if (e && typeof e === "object" && "code" in e && "message" in e) {
    const o = e as { code: unknown; message: unknown; message_en?: unknown };
    return new WalletError(String(o.code), String(o.message), typeof o.message_en === "string" && o.message_en ? o.message_en : undefined);
  }
  return new WalletError("internal", e instanceof Error ? e.message : String(e));
}

/** 走 Tauri IPC 的实现。收发消息只用外壳定义的几个命令，不直接碰文件系统和网络。 */
export async function createTauriTransport(): Promise<Transport> {
  const { invoke } = await import("@tauri-apps/api/core");
  const { listen } = await import("@tauri-apps/api/event");
  const handlers = new Set<EventHandler>();
  await listen<{ event: string; data: unknown }>("wallet-event", (e) => {
    for (const h of handlers) (h as (event: string, data: unknown) => void)(e.payload.event, e.payload.data);
  });
  let nextId = 1;
  return {
    kind: "tauri",
    async call(method, params, opts) {
      // 编号由界面这边定，这样进度通知一到就能对上是哪一次请求。
      const id = nextId++;
      opts?.onRequestId?.(id);
      try {
        return await invoke("wallet_call", { id, method, params: params ?? null });
      } catch (e) {
        throw toWalletError(e);
      }
    },
    subscribe(handler) {
      handlers.add(handler);
      return () => handlers.delete(handler);
    },
    pickSavePath: (defaultName) => invoke<string | null>("pick_save_path", { defaultName }),
    pickOpenPath: (title) => invoke<string | null>("pick_open_path", { title }),
    pickOpenPaths: (title) => invoke<string[]>("pick_open_paths", { title }),
    pickFolder: (title) => invoke<string | null>("pick_folder", { title }),
    openExternal: (url) => invoke<void>("open_external", { url }),
  };
}

export function isTauri(): boolean {
  return "__TAURI_INTERNALS__" in window;
}
