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
import { useEffect, useId, useRef, useState, type ComponentType, type KeyboardEvent, type ReactNode } from "react";
import { NavLink, Outlet, useLocation } from "react-router";
import { ActivityDrawer } from "./activity";
import { AssetDrawer } from "./flows/asset";
import { ReceiveModal } from "./flows/receive";
import { RedeemFlow, RegisterFlow, SendFlow, TransferFlow } from "./flows/tx";
import { useM } from "./i18n";
import type { Messages } from "./i18n/zh";
import { DragStrip, errorText, Modal } from "./kit";
import { useOverlay, type ModalState } from "./overlay";
import { ContactModal } from "./pages/Book";
import { AuditModal, GrantModal, ProofCheckModal } from "./pages/Docs";
import { CreateAccount, UnlockForm } from "./pages/Gate";
import { useActive, useWallet } from "./store";
import "./desktop.css";

type Icon = ComponentType<{ size?: number; className?: string }>;

/** 依次是查看、交易和工具。 */
type Entry = { label: keyof Messages["nav"]; icon: Icon } & ({ to: string } | { modal: ModalState });
const NAV: Entry[][] = [
  [
    { to: "/", label: "overview", icon: LayoutGrid },
    { to: "/accounts", label: "accounts", icon: Wallet },
    { to: "/assets", label: "assets", icon: Files },
  ],
  [
    { modal: { kind: "send" }, label: "send", icon: ArrowUpRight },
    { modal: { kind: "receive" }, label: "receive", icon: ArrowDownLeft },
    { to: "/issue", label: "issue", icon: FilePlus2 },
  ],
  [
    { to: "/docs", label: "docs", icon: ShieldCheck },
    { to: "/book", label: "book", icon: BookUser },
  ],
];

const WINDOWS = navigator.userAgent.includes("Windows");

function NavList() {
  const m = useM();
  const { openModal } = useOverlay();
  return (
    <div className="side-nav">
      {NAV.map((group) => (
        <div key={group[0]?.label} className="side-group">
          {group.map((n) => {
            const label = <><n.icon aria-hidden size={19} />{m.nav[n.label] as string}</>;
            return "modal" in n ? (
              <button key={n.label} type="button" onClick={() => openModal(n.modal)} className="side-link">
                {label}
              </button>
            ) : (
              <NavLink key={n.label} to={n.to} end={n.to === "/"} className="side-link">
                {label}
              </NavLink>
            );
          })}
        </div>
      ))}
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
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    const selected = menu.current?.querySelector<HTMLButtonElement>('[aria-checked="true"]');
    selected?.focus();
    const outside = (e: Event) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("focusin", outside);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("focusin", outside);
    };
  }, [open]);

  function close() {
    setOpen(false);
    trigger.current?.focus();
  }

  function onKey(e: KeyboardEvent<HTMLDivElement>) {
    if (e.nativeEvent.isComposing || e.defaultPrevented) return;
    if (open && (e.key === "Escape" || e.key === "Tab")) {
      if (e.key === "Escape") e.preventDefault();
      close();
      return;
    }
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
    if (!open && (e.key === "Home" || e.key === "End")) return;
    e.preventDefault();
    if (!open) return setOpen(true);
    const items = Array.from(menu.current!.querySelectorAll("button"));
    const at = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1 : at + (e.key === "ArrowUp" ? -1 : 1);
    items[(next + items.length) % items.length]?.focus();
  }

  return (
    <div ref={box} className="relative border-t border-line-strong" onKeyDown={onKey}>
      <button
        ref={trigger}
        type="button"
        aria-haspopup="menu"
        aria-controls={open ? menuId : undefined}
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="side-account"
        title={me.name}
      >
        <Identicon value={me.address} size={32} />
        <span className="min-w-0 flex-1">
          <span className="block truncate leading-snug font-semibold">{me.name}</span>
          <span className="block font-mono text-[0.8rem] text-fg-2">
            {me.address.slice(0, 6)}…{me.address.slice(-4)}
          </span>
        </span>
        <ChevronsUpDown size={16} className="shrink-0 text-fg-2" />
      </button>
      {open && (
        <div
          ref={menu}
          id={menuId}
          role="menu"
          aria-label={m.nav.accounts}
          className="account-menu animate-fade-in absolute bottom-full left-3 z-10 mb-2 overflow-hidden rounded-control border border-line-strong bg-raised shadow-panel"
        >
          <div className="max-h-64 overflow-y-auto py-1">
            {accounts.map((a) => (
              <button
                key={a.name}
                type="button"
                role="menuitemradio"
                aria-checked={a.name === me.name}
                tabIndex={-1}
                title={a.name}
                onClick={() => {
                  close();
                  if (a.name === me.name) return;
                  if (a.unlocked) setActive(a.name);
                  else openModal({ kind: "unlock", name: a.name });
                }}
              >
                <Identicon value={a.address} size={26} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium">{a.name}</span>
                  <span className="block font-mono text-[0.8rem] text-fg-2">
                    {a.address.slice(0, 6)}…{a.address.slice(-4)}
                  </span>
                </span>
                {a.name === me.name ? <Check size={16} aria-label={m.nav.current} /> : !a.unlocked && <Lock size={15} className="text-fg-2" aria-label={m.nav.locked} />}
              </button>
            ))}
          </div>
          <button
            type="button"
            role="menuitem"
            tabIndex={-1}
            onClick={() => {
              close();
              openModal({ kind: "create" });
            }}
            className="border-t border-line-strong"
          >
            <Plus size={18} />
            {m.nav.newAccount}
          </button>
        </div>
      )}
    </div>
  );
}

/** 节点状态：连上时只显示高度，地址放在悬停提示里。 */
function NodeStatus() {
  const m = useM();
  const { head, settings } = useWallet();
  const status = head?.connected ? head.status : undefined;
  return (
    <span className="mx-1.5 inline-flex items-center gap-2 text-fg-2" title={m.nav.node(settings.rpc_url)}>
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
  const { t, hidden, toggleHidden, lockAll, head, settings, toast, active } = useWallet();
  const { busy } = useOverlay();
  const location = useLocation();
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    if (location.hash !== "#activity") main.current?.scrollTo(0, 0);
  }, [location.pathname, location.hash, active?.name]);

  return (
    <div className="relative flex h-full">
      <DragStrip />
      {/* macOS 上顶部留给窗口的红黄绿按钮。Windows 有自己的标题栏，不用留。 */}
      <nav aria-label={m.nav.main} inert={busy} className={cx("side", WINDOWS ? "pt-4" : "pt-14")}>
        {/* logo 的画布四周有留白，往左挪一点，图形才和下面的图标对齐。 */}
        <Logo height={32} className="mb-5 ml-[calc(1.5rem-4px)] shrink-0" />
        <NavList />
        <div className="mt-auto shrink-0">
          <AccountSwitcher />
        </div>
      </nav>

      <div className="flex min-w-0 flex-1 flex-col">
        <header data-tauri-drag-region inert={busy} className="wallet-bar z-[1] flex shrink-0 items-center justify-end gap-2 border-b border-line px-(--pad)">
          {t.kind === "mock" && (
            <span title={m.nav.demoHint} className="rounded-chip bg-warn/15 px-2 py-0.5 text-warn">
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
          <BarButton label={m.nav.lock} onClick={() => void lockAll().catch((e) => toast("bad", errorText(e)))}>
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
    </div>
  );
}

/** 当前打开的抽屉和弹窗。 */
function Overlays() {
  const text = useM();
  const { modal: m, drawer: d, closeModal, closeDrawer } = useOverlay();
  const me = useActive();
  const [accountBusy, setAccountBusy] = useState(false);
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
        <Modal title={`${text.nav.unlockAccount} ${m.name}`} locked={accountBusy} onClose={closeModal}>
          <UnlockForm name={m.name} onDone={closeModal} onBusyChange={setAccountBusy} />
        </Modal>
      )}
      {m?.kind === "create" && (
        <Modal title={text.nav.newAccount} locked={accountBusy} onClose={closeModal}>
          <CreateAccount inModal onDone={closeModal} onCancel={closeModal} onBusyChange={setAccountBusy} />
        </Modal>
      )}
    </>
  );
}
