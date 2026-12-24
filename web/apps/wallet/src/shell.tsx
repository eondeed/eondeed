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
import { IssueFlow, RedeemFlow, RegisterFlow, SendFlow, TransferFlow } from "./flows/tx";
import { useM } from "./i18n";
import type { Messages } from "./i18n/zh";
import { DragStrip, Modal, Toasts } from "./kit";
import { useOverlay, type ModalState } from "./overlay";
import { ContactModal } from "./pages/Book";
import { AuditModal, GrantModal, ProofCheckModal, VerifyDocModal } from "./pages/Docs";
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
  { modal: { kind: "issue" }, label: "issue", icon: FilePlus2 },
  { to: "/docs", label: "docs", icon: ShieldCheck },
  { to: "/book", label: "book", icon: BookUser },
];

const WINDOWS = navigator.userAgent.includes("Windows");

const itemClass = "flex h-11 w-full items-center gap-3.5 rounded-control px-3 text-left transition-colors";
const idleClass = "text-fg-2 hover:bg-line/60 hover:text-fg";

function NavList() {
  const m = useM();
  const { openModal } = useOverlay();
  return (
    <div className="grid gap-0.5">
      {NAV.map((n) => {
        const text = m.nav[n.label] as string;
        if ("modal" in n) {
          return (
            <button key={n.label} type="button" onClick={() => openModal(n.modal)} className={cx(itemClass, idleClass)}>
              <n.icon size={18} />
              {text}
            </button>
          );
        }
        return (
          <NavLink key={n.label} to={n.to} end={n.to === "/"} className={({ isActive }) => cx(itemClass, isActive ? "bg-line font-medium text-fg" : idleClass)}>
            {({ isActive }) => (
              <>
                <n.icon size={18} className={isActive ? "text-brand" : undefined} />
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
    <div ref={box} className="relative">
      {open && (
        <div role="menu" className="animate-fade-in absolute right-0 bottom-full left-0 mb-2 overflow-hidden rounded-control border border-line-strong bg-raised shadow-panel">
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
                  className="flex w-full items-center gap-2.5 px-3 py-2 text-left text-sm hover:bg-line/60"
                >
                  <Identicon value={a.address} />
                  <span className="min-w-0 flex-1 truncate">{a.name}</span>
                  {a.name === me.name ? <Check size={14} className="text-fg-2" aria-label={m.nav.current} /> : !a.unlocked ? <Lock size={13} className="text-fg-3" aria-label={m.nav.locked} /> : null}
                </button>
              </li>
            ))}
          </ul>
          <button
            type="button"
            role="menuitem"
            onClick={() => (setOpen(false), openModal({ kind: "create" }))}
            className="flex w-full items-center gap-2.5 border-t border-line px-3 py-2.5 text-left text-sm text-fg-2 hover:bg-line/60 hover:text-fg"
          >
            <Plus size={15} />
            {m.nav.newAccount}
          </button>
        </div>
      )}
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-2.5 rounded-control px-3 py-2.5 text-left hover:bg-line/60"
      >
        <Identicon value={me.address} size={26} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium">{me.name}</span>
          <span className="block font-mono text-[0.72rem] text-fg-3">
            {me.address.slice(0, 6)}…{me.address.slice(-4)}
          </span>
        </span>
        <ChevronsUpDown size={15} className="shrink-0 text-fg-3" />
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
    <span className="mr-2 inline-flex items-center gap-2 text-sm text-fg-2" title={m.nav.node(settings.rpc_url)}>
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

const barClass = "grid size-9 place-items-center rounded-control hover:bg-line hover:text-fg";

function BarButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} className={cx(barClass, "text-fg-2")}>
      {children}
    </button>
  );
}

export function Shell() {
  const m = useM();
  const { t, hidden, toggleHidden, lockAll, head, settings } = useWallet();
  const location = useLocation();
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    main.current?.scrollTo(0, 0);
  }, [location.pathname]);

  return (
    <div className="relative flex h-full">
      <DragStrip />
      {/* macOS 上顶部留给窗口的红黄绿按钮。Windows 有自己的标题栏，不用留。 */}
      <nav aria-label={m.nav.main} className={cx("flex w-60 shrink-0 flex-col bg-surface px-3 pb-3", WINDOWS ? "pt-3.5" : "pt-14")}>
        <Logo height={30} className="mb-6 ml-1.5 shrink-0" />
        <NavList />
        <div className="mt-auto pt-4">
          <AccountSwitcher />
        </div>
      </nav>

      <div className="flex min-w-0 flex-1 flex-col">
        <header data-tauri-drag-region className="z-[1] flex h-14 shrink-0 items-center justify-end gap-1 px-6">
          {t.kind === "mock" && (
            <span title={m.nav.demoHint} className="mr-3 rounded-chip bg-warn/15 px-2 py-0.5 text-sm text-warn">
              {m.nav.demo}
            </span>
          )}
          <NodeStatus />
          <BarButton label={hidden ? m.nav.showAmounts : m.nav.hideAmounts} onClick={toggleHidden}>
            {hidden ? <EyeOff size={18} /> : <Eye size={18} />}
          </BarButton>
          <NavLink to="/settings" aria-label={m.nav.settings} title={m.nav.settings} className={({ isActive }) => cx(barClass, isActive ? "bg-line text-brand" : "text-fg-2")}>
            <Settings size={18} />
          </NavLink>
          <BarButton label={m.nav.lock} onClick={() => void lockAll()}>
            <LockKeyhole size={18} />
          </BarButton>
        </header>
        {head && !head.connected && (
          // 和下面的内容区一样留出滚动条的宽度，左右才对得齐。
          <div className="shrink-0 overflow-hidden px-8 pb-3 [scrollbar-gutter:stable]">
            <p role="alert" className="mx-auto flex max-w-5xl items-start gap-2.5 rounded-control bg-bad/12 px-4 py-2.5 text-sm">
              <CloudOff aria-hidden size={16} className="mt-0.5 shrink-0 text-bad" />
              {m.nav.offlineBanner(settings.rpc_url)}
            </p>
          </div>
        )}
        <main ref={main} className="min-h-0 min-w-0 flex-1 overflow-y-auto px-8 pt-2 pb-10 [scrollbar-gutter:stable]">
          <div className="mx-auto max-w-5xl">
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
          {m.kind === "issue" && <IssueFlow onClose={closeModal} />}
          {m.kind === "register" && <RegisterFlow onClose={closeModal} />}
          {m.kind === "transfer" && <TransferFlow asset={m.asset} onClose={closeModal} />}
          {m.kind === "redeem" && <RedeemFlow asset={m.asset} onClose={closeModal} />}
          {m.kind === "verify" && <VerifyDocModal assetId={m.assetId} onClose={closeModal} />}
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
