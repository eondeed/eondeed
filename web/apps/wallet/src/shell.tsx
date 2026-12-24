// 主界面的骨架：左边导航，上面状态栏，中间内容；弹窗和抽屉盖在上面。
import { formatInt } from "@eondeed/sdk";
import { cx, Identicon } from "@eondeed/ui";
import {
  ArrowDownLeft,
  ArrowUpRight,
  BookUser,
  ChevronsUpDown,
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
import { Mark } from "./brand";
import { AssetDrawer } from "./flows/asset";
import { ReceiveModal } from "./flows/receive";
import { IssueFlow, RedeemFlow, RegisterFlow, SendFlow, TransferFlow } from "./flows/tx";
import { Modal, Toasts } from "./kit";
import { useOverlay, type ModalState } from "./overlay";
import { ContactModal } from "./pages/Book";
import { AuditModal, GrantModal, ProofCheckModal, VerifyDocModal } from "./pages/Docs";
import { CreateAccount, UnlockForm } from "./pages/Gate";
import { useActive, useWallet } from "./store";

type Icon = ComponentType<{ size?: number; className?: string }>;

const PAGES: { to: string; label: string; icon: Icon; end?: boolean }[] = [
  { to: "/", label: "总览", icon: LayoutGrid, end: true },
  { to: "/accounts", label: "账户", icon: Wallet },
  { to: "/assets", label: "仓单", icon: Files },
];
const ACTIONS: { modal: ModalState; label: string; icon: Icon }[] = [
  { modal: { kind: "send" }, label: "发送", icon: ArrowUpRight },
  { modal: { kind: "receive" }, label: "接收", icon: ArrowDownLeft },
  { modal: { kind: "issue" }, label: "签发", icon: FilePlus2 },
];
const TOOLS: { to: string; label: string; icon: Icon }[] = [
  { to: "/docs", label: "资料与审计", icon: ShieldCheck },
  { to: "/book", label: "地址簿", icon: BookUser },
  { to: "/settings", label: "设置", icon: Settings },
];
const TITLES: Record<string, string> = Object.fromEntries([...PAGES, ...TOOLS].map((p) => [p.to, p.label]));

const itemClass = "flex h-10 w-full items-center gap-3 rounded-control px-3 text-left text-[0.95rem] transition-colors";

function NavItem({ to, label, icon: I, end }: { to: string; label: string; icon: Icon; end?: boolean }) {
  return (
    <NavLink to={to} end={end} className={({ isActive }) => cx(itemClass, isActive ? "bg-line text-fg" : "text-fg-2 hover:bg-line/50 hover:text-fg")}>
      <I size={17} />
      {label}
    </NavLink>
  );
}

/** 侧栏底部：当前账户，点开可以换账户。 */
function AccountSwitcher() {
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
                  {a.name === me.name ? <span className="text-xs text-fg-3">当前</span> : !a.unlocked ? <Lock size={13} className="text-fg-3" aria-label="已上锁" /> : null}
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
            新建账户
          </button>
        </div>
      )}
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-2.5 rounded-control border border-line px-3 py-2.5 text-left hover:border-line-strong"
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

function NodeStatus() {
  const { head, settings } = useWallet();
  const ok = head?.connected && head.status;
  return (
    <span className="inline-flex items-center gap-2 text-sm text-fg-2" title={`节点 ${settings.rpc_url}`}>
      <span aria-hidden className={cx("size-2 rounded-full", ok ? "bg-ok" : head ? "bg-bad" : "bg-off")} />
      {ok && head.status ? (
        <span>
          高度 <span className="num text-fg">{formatInt(head.status.height)}</span>
        </span>
      ) : head ? (
        "连不上节点"
      ) : (
        "正在连接"
      )}
    </span>
  );
}

function BarButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} className="grid size-9 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg">
      {children}
    </button>
  );
}

export function Shell() {
  const { t, hidden, toggleHidden, lockAll, head, settings } = useWallet();
  const { openModal } = useOverlay();
  const location = useLocation();
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    main.current?.scrollTo(0, 0);
  }, [location.pathname]);

  return (
    <div className="flex h-full">
      <nav aria-label="主导航" className="flex w-58 shrink-0 flex-col border-r border-line bg-surface px-3 pt-5 pb-3">
        <div className="mb-6 flex items-center gap-2.5 px-2.5">
          <Mark />
          <span className="text-[1.05rem] font-semibold tracking-tight">EonDeed 钱包</span>
        </div>
        <div className="grid gap-0.5">
          {PAGES.map((p) => (
            <NavItem key={p.to} {...p} />
          ))}
        </div>
        <div className="my-3 border-t border-line" />
        <div className="grid gap-0.5">
          {ACTIONS.map((a) => (
            <button key={a.label} type="button" onClick={() => openModal(a.modal)} className={cx(itemClass, "text-fg-2 hover:bg-line/50 hover:text-fg")}>
              <a.icon size={17} />
              {a.label}
            </button>
          ))}
        </div>
        <div className="my-3 border-t border-line" />
        <div className="grid gap-0.5">
          {TOOLS.map((p) => (
            <NavItem key={p.to} {...p} />
          ))}
        </div>
        <div className="mt-auto pt-4">
          <AccountSwitcher />
        </div>
      </nav>

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center justify-between gap-4 border-b border-line px-7">
          <h1 className="text-lg font-semibold tracking-tight">{TITLES[location.pathname] ?? "钱包"}</h1>
          <div className="flex items-center gap-1">
            <span className="mr-3">
              <NodeStatus />
            </span>
            <BarButton label={hidden ? "显示金额" : "隐藏金额"} onClick={toggleHidden}>
              {hidden ? <EyeOff size={17} /> : <Eye size={17} />}
            </BarButton>
            <BarButton label="上锁" onClick={() => void lockAll()}>
              <LockKeyhole size={17} />
            </BarButton>
          </div>
        </header>
        {t.kind === "mock" && <p className="shrink-0 border-b border-line bg-warn/10 px-7 py-1.5 text-sm">演示数据：这里没有连接钱包后台，账户、余额和交易都是编的。</p>}
        {head && !head.connected && (
          <p role="alert" className="shrink-0 border-b border-line bg-bad/10 px-7 py-1.5 text-sm">
            连不上节点 {settings.rpc_url}。看到的余额和仓单可能不是最新的，交易也发不出去。到“设置”里检查节点地址。
          </p>
        )}
        <main ref={main} className="min-h-0 min-w-0 flex-1 overflow-y-auto px-7 py-6">
          <div className="mx-auto max-w-6xl">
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
        <Modal title="解锁账户" onClose={closeModal}>
          <UnlockForm name={m.name} onDone={closeModal} onCancel={closeModal} />
        </Modal>
      )}
      {m?.kind === "create" && (
        <Modal title="新建账户" onClose={closeModal}>
          <CreateAccount inModal onDone={closeModal} onCancel={closeModal} />
        </Modal>
      )}
    </>
  );
}
