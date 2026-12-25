// 弹窗和抽屉的开关。抽屉在下，弹窗在上，可以叠着开（在仓单抽屉里点“转让”）。
import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import { currentMessages } from "./i18n";
import { useWallet } from "./store";
import type { Activity, Contact, WalletAsset } from "./types";

export type ModalState =
  | { kind: "send"; to?: string }
  | { kind: "receive" }
  | { kind: "register" }
  | { kind: "transfer"; asset: WalletAsset }
  | { kind: "redeem"; asset: WalletAsset }
  | { kind: "unlock"; name: string }
  | { kind: "create" }
  | { kind: "grant"; assetId?: string }
  | { kind: "audit"; assetId?: string }
  | { kind: "proof-check" }
  | { kind: "contact"; contact?: Contact; address?: string };

export type DrawerState = { kind: "asset"; id: string } | { kind: "activity"; item: Activity };

interface Overlay {
  modal: ModalState | null;
  drawer: DrawerState | null;
  openModal: (m: ModalState) => void;
  openDrawer: (d: DrawerState) => void;
  closeModal: () => void;
  closeDrawer: () => void;
  /** 整页的流程正在签名，这时不让从导航离开。弹窗自己会挡住后面，用不到它。 */
  busy: boolean;
  setBusy: (v: boolean) => void;
}

const Ctx = createContext<Overlay | null>(null);

export function OverlayProvider({ children }: { children: ReactNode }) {
  const [modal, setModal] = useState<ModalState | null>(null);
  const [drawer, setDrawer] = useState<DrawerState | null>(null);
  const [busy, setBusy] = useState(false);
  const value = useMemo<Overlay>(
    () => ({
      modal,
      drawer,
      openModal: setModal,
      openDrawer: setDrawer,
      closeModal: () => setModal(null),
      closeDrawer: () => setDrawer(null),
      busy,
      setBusy,
    }),
    [modal, drawer, busy],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useOverlay(): Overlay {
  const o = useContext(Ctx);
  if (!o) throw new Error("OverlayProvider 还没有挂上");
  return o;
}

/** 在区块浏览器里打开一个页面（用系统浏览器）。 */
export function useExplorer(): (path: string) => void {
  const { t, settings, toast } = useWallet();
  return (path) => {
    const url = settings.explorer_url.replace(/\/$/, "") + path;
    t.openExternal(url).catch(() => toast("bad", currentMessages().kit.openFailed(url)));
  };
}
