// 主界面的骨架：左边一列导航，右上角一排图标，中间内容；弹窗和抽屉盖在上面。
import { formatInt } from "@eondeed/sdk";
import { cx, Identicon, Logo } from "@eondeed/ui";
import {
  ArrowDownLeft,
  ArrowUpRight,
  BookUser,
  Check,
  ChevronsUpDown,
  CloudOff,
  Eye,
  EyeOff,
  FilePlus2,
  Files,
  LayoutGrid,
  Lock,
  LockKeyhole,
  Plus,
  Settings,
  ShieldCheck,
  Wallet,
} from "lucide-react";
import { useEffect, useRef, useState, type ComponentType, type ReactNode } from "react";
import { NavLink, Outlet, useLocation } from "react-router";
import { ActivityDrawer } from "./activity";
import { AssetDrawer } from "./flows/asset";
import { ReceiveModal } from "./flows/receive";
import { RedeemFlow, RegisterFlow, SendFlow, TransferFlow } from "./flows/tx";
import { useM } from "./i18n";
import type { Messages } from "./i18n/zh";
import { DragStrip, Modal, Toasts } from "./kit";
import { useOverlay, type ModalState } from "./overlay";
import { ContactModal } from "./pages/Book";
import { AuditModal, GrantModal, ProofCheckModal } from "./pages/Docs";
import { CreateAccount, UnlockForm } from "./pages/Gate";
import { useActive, useWallet } from "./store";

type Icon = ComponentType<{ size?: number; className?: string }>;

/** 侧栏一列到底：有的是页面，有的直接打开一个操作。 */
type Entry = { label: keyof Messages["nav"]; icon: Icon } & ({ to: string } | { modal: ModalState });
const NAV: Entry[] = [
  { to: "/", label: "overview", icon: LayoutGrid },
  { to: "/accounts", label: "accounts", icon: Wallet },
  { to: "/assets", label: "assets", icon: Files },
  { modal: { kind: "send" }, label: "send", icon: ArrowUpRight },
  { modal: { kind: "receive" }, label: "receive", icon: ArrowDownLeft },
  { to: "/issue", label: "issue", icon: FilePlus2 },
  { to: "/docs", label: "docs", icon: ShieldCheck },
  { to: "/book", label: "book", icon: BookUser },
];

const WINDOWS = navigator.userAgent.includes("Windows");

function NavList() {
  const m = useM();
  const { openModal } = useOverlay();
  return (
    <div>
      {NAV.map((n) => {
        const text = m.nav[n.label] as string;
        if ("modal" in n) {
          return (
            <button key={n.label} type="button" onClick={() => openModal(n.modal)} className="side-link">
              <n.icon size={19} />
              {text}
            </button>
          );
        }
        return (
          <NavLink key={n.label} to={n.to} end={n.to === "/"} className="side-link">
            {({ isActive }) => (
              <>
                <n.icon size={19} className={isActive ? "text-brand" : undefined} />
                {text}
              </>
            )}
          </NavLink>
        );
      })}
    </div>
  );
}

/** 侧栏底部：当前账户，点开可以换账户。 */
function AccountSwitcher() {
  const m = useM();
  const me = useActive();
  const { accounts, setActive } = useWallet();
  const { openModal } = useOverlay();
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => !box.current?.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);
  return (
    <div ref={box} className="relative border-t border-line-strong">
      {open && (
        <div role="menu" className="animate-fade-in absolute right-3 bottom-full left-3 mb-2 overflow-hidden rounded-control border border-line-strong bg-raised shadow-panel">
          <ul className="max-h-64 overflow-y-auto py-1">
            {accounts.map((a) => (
              <li key={a.name}>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setOpen(false);
                    if (a.name === me.name) return;
                    if (a.unlocked) setActive(a.name);
                    else openModal({ kind: "unlock", name: a.name });
                  }}
                  className="flex w-full items-center gap-3 px-4 py-2.5 text-left hover:bg-line"
                >
                  <Identicon value={a.address} />
                  <span className="min-w-0 flex-1 truncate">{a.name}</span>
                  {a.name === me.name ? <Check size={16} className="text-fg-2" aria-label={m.nav.current} /> : !a.unlocked ? <Lock size={15} className="text-fg-3" aria-label={m.nav.locked} /> : null}
                </button>
              </li>
            ))}
          </ul>
          <button
            type="button"
            role="menuitem"
            onClick={() => (setOpen(false), openModal({ kind: "create" }))}
            className="flex w-full items-center gap-3 border-t border-line-strong px-4 py-3 text-left text-fg-2 hover:bg-line hover:text-fg"
          >
            <Plus size={18} />
            {m.nav.newAccount}
          </button>
        </div>
      )}
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="side-account"
      >
        <Identicon value={me.address} size={30} />
        <span className="min-w-0 flex-1">
          <span className="block truncate leading-snug font-semibold">{me.name}</span>
          <span className="block font-mono text-[0.8rem] text-fg-2">
            {me.address.slice(0, 6)}…{me.address.slice(-4)}
          </span>
        </span>
        <ChevronsUpDown size={16} className="shrink-0 text-fg-2" />
      </button>
    </div>
  );
}

/** 节点状态：连上时只显示高度，地址放在悬停提示里。 */
function NodeStatus() {
  const m = useM();
  const { head, settings } = useWallet();
  const status = head?.connected ? head.status : undefined;
  return (
    <span className="mr-3 inline-flex items-center gap-2 text-fg-2" title={m.nav.node(settings.rpc_url)}>
      <span aria-hidden className={cx("size-2 rounded-full", status ? "bg-ok" : head ? "bg-bad" : "bg-off")} />
      {status ? (
        <span>
          {m.nav.height} <span className="num text-fg">{formatInt(status.height)}</span>
        </span>
      ) : head ? (
        m.nav.offline
      ) : (
        m.nav.connecting
      )}
    </span>
  );
}

function BarButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} className="icon-btn">
      {children}
    </button>
  );
}

export function Shell() {
  const m = useM();
  const { t, hidden, toggleHidden, lockAll, head, settings } = useWallet();
  const { busy } = useOverlay();
  const location = useLocation();
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    main.current?.scrollTo(0, 0);
  }, [location.pathname]);

  return (
    <div className="relative flex h-full">
      <DragStrip />
      {/* macOS 上顶部留给窗口的红黄绿按钮。Windows 有自己的标题栏，不用留。 */}
      <nav aria-label={m.nav.main} inert={busy} className={cx("side", WINDOWS ? "pt-4" : "pt-14")}>
        {/* logo 的画布四周有留白，往左挪一点，图形才和下面的图标对齐。 */}
        <Logo height={32} className="mb-5 ml-[calc(1.5rem-4px)] shrink-0" />
        <NavList />
        <div className="mt-auto pt-4">
          <AccountSwitcher />
        </div>
      </nav>

      <div className="flex min-w-0 flex-1 flex-col">
        <header data-tauri-drag-region inert={busy} className="z-[1] flex h-16 shrink-0 items-center justify-end gap-2 px-(--pad)">
          {t.kind === "mock" && (
            <span title={m.nav.demoHint} className="mr-4 rounded-chip bg-warn/15 px-2 py-0.5 text-warn">
              {m.nav.demo}
            </span>
          )}
          <NodeStatus />
          <BarButton label={hidden ? m.nav.showAmounts : m.nav.hideAmounts} onClick={toggleHidden}>
            {hidden ? <EyeOff size={18} /> : <Eye size={18} />}
          </BarButton>
          <NavLink to="/settings" aria-label={m.nav.settings} title={m.nav.settings} className="icon-btn">
            <Settings size={18} />
          </NavLink>
          <BarButton label={m.nav.lock} onClick={() => void lockAll()}>
            <LockKeyhole size={18} />
          </BarButton>
        </header>
        {head && !head.connected && (
          <p role="alert" className="flex shrink-0 items-start gap-3 bg-bad/12 px-(--pad) py-3">
            <CloudOff aria-hidden size={18} className="mt-[0.25em] shrink-0 text-bad" />
            {m.nav.offlineBanner(settings.rpc_url)}
          </p>
        )}
        <main ref={main} className="min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto">
          <div className="page">
            <Outlet />
          </div>
        </main>
      </div>
      <Overlays />
      <Toasts />
    </div>
  );
}

/** 当前打开的抽屉和弹窗。 */
function Overlays() {
  const text = useM();
  const { modal: m, drawer: d, closeModal, closeDrawer } = useOverlay();
  const me = useActive();
  return (
    <>
      {d?.kind === "asset" && <AssetDrawer key={d.id} id={d.id} onClose={closeDrawer} />}
      {d?.kind === "activity" && <ActivityDrawer key={d.item.txid} item={d.item} onClose={closeDrawer} />}
      {/* 换了账户，开着的流程就作废：key 带上账户名。 */}
      {m && (
        <div key={`${me.name}:${m.kind}`}>
          {m.kind === "send" && <SendFlow to={m.to} onClose={closeModal} />}
          {m.kind === "receive" && <ReceiveModal onClose={closeModal} />}
          {m.kind === "register" && <RegisterFlow onClose={closeModal} />}
          {m.kind === "transfer" && <TransferFlow asset={m.asset} onClose={closeModal} />}
          {m.kind === "redeem" && <RedeemFlow asset={m.asset} onClose={closeModal} />}
          {m.kind === "grant" && <GrantModal assetId={m.assetId} onClose={closeModal} />}
          {m.kind === "audit" && <AuditModal assetId={m.assetId} onClose={closeModal} />}
          {m.kind === "proof-check" && <ProofCheckModal onClose={closeModal} />}
          {m.kind === "contact" && <ContactModal contact={m.contact} address={m.address} onClose={closeModal} />}
        </div>
      )}
      {m?.kind === "unlock" && (
        <Modal title={`${text.nav.unlockAccount} ${m.name}`} onClose={closeModal}>
          <UnlockForm name={m.name} onDone={closeModal} />
        </Modal>
      )}
      {m?.kind === "create" && (
        <Modal title={text.nav.newAccount} onClose={closeModal}>
          <CreateAccount inModal onDone={closeModal} onCancel={closeModal} />
        </Modal>
      )}
    </>
  );
}
