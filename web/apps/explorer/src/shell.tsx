import { formatInt, shortHash, type SearchMatch } from "@eondeed/sdk";
import { cx, ThemeToggle, useTheme } from "@eondeed/ui";
import { Search } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { MOCK, useApi, useLive } from "./api";
import { to, toSearchHit } from "./routes";

const NAV = [
  { href: to.home(), label: "总览", end: true },
  { href: to.blocks(), label: "区块" },
  { href: to.txs(), label: "交易" },
  { href: to.assets(), label: "仓单" },
  { href: to.validators(), label: "验证者" },
  { href: to.nodes(), label: "节点" },
  { href: to.params(), label: "链参数" },
];

/** 标志：两个相扣的环，一个是 ML-DSA-44，一个是 SLH-DSA。 */
function Mark() {
  return (
    <svg aria-hidden width="30" height="20" viewBox="0 0 30 20" fill="none" strokeWidth="2.4">
      <circle cx="10" cy="10" r="7.4" className="stroke-mldsa" />
      <circle cx="20" cy="10" r="7.4" className="stroke-slhdsa" />
    </svg>
  );
}

const KIND_LABEL: Record<SearchMatch["kind"], string> = { block: "区块", tx: "交易", asset: "仓单", address: "地址" };

function SearchBox() {
  const api = useApi();
  const navigate = useNavigate();
  const location = useLocation();
  const listId = useId();
  const [q, setQ] = useState("");
  const [matches, setMatches] = useState<SearchMatch[]>([]);
  const [message, setMessage] = useState("");
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLFormElement>(null);

  // 换页后收起结果。
  useEffect(() => {
    setOpen(false);
    setQ("");
  }, [location.pathname]);

  // 输入停顿后查前缀。
  useEffect(() => {
    const term = q.trim().toLowerCase();
    setMessage("");
    if (term.length < 4 || !/^[0-9a-f]+$/.test(term)) {
      setMatches([]);
      return;
    }
    let stale = false;
    const t = setTimeout(() => {
      api
        .search(term)
        .then((r) => {
          if (stale) return;
          setMatches(r.kind && r.matches.length === 0 ? [{ kind: r.kind, ref: r.ref }] : r.matches);
          setOpen(true);
        })
        .catch(() => undefined);
    }, 180);
    return () => {
      stale = true;
      clearTimeout(t);
    };
  }, [q, api]);

  useEffect(() => {
    const close = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    const term = q.trim();
    if (!term) return;
    try {
      const r = await api.search(term);
      if (r.kind) {
        navigate(toSearchHit(r.kind, r.ref));
      } else if (r.matches.length > 0) {
        setMatches(r.matches);
        setOpen(true);
      } else {
        setMatches([]);
        setMessage("没有找到。可以输入区块高度，或者交易、区块、仓单、地址 ID 的前几位（至少 4 位十六进制）。");
        setOpen(true);
      }
    } catch (err) {
      setMessage(err instanceof Error ? err.message : "搜索失败");
      setOpen(true);
    }
  }

  return (
    <form ref={box} onSubmit={submit} role="search" className="relative w-full max-w-xl">
      <Search aria-hidden size={16} className="pointer-events-none absolute top-1/2 left-3.5 -translate-y-1/2 text-fg-3" />
      <input
        value={q}
        onChange={(e) => setQ(e.target.value)}
        onFocus={() => (matches.length > 0 || message) && setOpen(true)}
        onKeyDown={(e) => e.key === "Escape" && setOpen(false)}
        aria-label="搜索区块、交易、仓单或地址"
        aria-controls={listId}
        placeholder="区块高度，或交易、仓单、地址的 ID"
        spellCheck={false}
        autoComplete="off"
        className="h-10 w-full rounded-control border border-line bg-sunken pr-3 pl-10 text-sm placeholder:text-fg-3 hover:border-line-strong focus:border-line-strong"
      />
      {open && (matches.length > 0 || message) && (
        <div
          id={listId}
          className="absolute inset-x-0 top-full z-20 mt-1.5 animate-fade-in overflow-hidden rounded-control border border-line-strong bg-raised shadow-panel"
        >
          {message && <p className="px-4 py-3 text-sm text-fg-2">{message}</p>}
          {matches.length > 0 && (
            <ul>
              {matches.map((m) => (
                <li key={m.kind + m.ref}>
                  <Link
                    to={toSearchHit(m.kind, m.ref)}
                    className="flex items-center gap-3 px-4 py-2 text-sm hover:bg-line"
                  >
                    <span className="w-8 shrink-0 text-fg-2">{KIND_LABEL[m.kind]}</span>
                    <span className="truncate font-mono text-[0.86em]">
                      {m.kind === "block" ? `高度 ${formatInt(Number(m.ref))}` : shortHash(m.ref, 20, 12)}
                    </span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </form>
  );
}

function LiveDot() {
  const { connected } = useLive();
  return (
    <span className="inline-flex items-center gap-1.5 text-sm whitespace-nowrap text-fg-2" role="status">
      <span aria-hidden className={cx("size-1.5 rounded-full", connected ? "bg-ok" : "bg-warn")} />
      {connected ? "实时" : "正在重连"}
    </span>
  );
}

export function Shell() {
  const [theme, setTheme] = useTheme();
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="sticky top-0 z-10 border-b border-line bg-ink/85 backdrop-blur-md">
        <div className="mx-auto flex max-w-[1240px] items-center gap-4 px-5 py-3">
          <Link to={to.home()} className="flex shrink-0 items-center gap-2.5" aria-label="EonDeed 浏览器首页">
            <Mark />
            <span className="text-[1.05rem] font-semibold tracking-tight">EonDeed</span>
          </Link>
          <div className="flex flex-1 justify-center">
            <SearchBox />
          </div>
          <div className="flex shrink-0 items-center gap-3">
            <span className="max-sm:hidden">
              <LiveDot />
            </span>
            <ThemeToggle theme={theme} onChange={setTheme} />
          </div>
        </div>
        <nav aria-label="主导航" className="mx-auto max-w-[1240px] overflow-x-auto px-3">
          <ul className="flex gap-1">
            {NAV.map((n) => (
              <li key={n.href}>
                <NavLink
                  to={n.href}
                  end={n.end}
                  className={({ isActive }) =>
                    cx(
                      "block border-b-2 px-3 pt-1 pb-2.5 text-sm whitespace-nowrap transition-colors",
                      isActive ? "border-fg text-fg" : "border-transparent text-fg-2 hover:text-fg",
                    )
                  }
                >
                  {n.label}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
      </header>
      {MOCK && (
        <p role="note" className="border-b border-warn/30 bg-warn/10 px-5 py-2 text-center text-sm">
          演示数据：没有连接节点，页面上的区块、交易和仓单都是随机生成的。
        </p>
      )}
      <main className="mx-auto w-full max-w-[1240px] min-w-0 flex-1 px-5 py-7">
        <Outlet />
      </main>
      <footer className="border-t border-line px-5 py-5 text-center text-sm text-fg-3">
        EonDeed 多节点实验链。签名用 ML-DSA-44，长期仓单加签 SLH-DSA-SHA2-128s。
      </footer>
    </div>
  );
}

/** 页面标题。 */
export function PageTitle({ title, sub, aside }: { title: React.ReactNode; sub?: React.ReactNode; aside?: React.ReactNode }) {
  return (
    <div className="mb-5 flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-0">
        <h1 className="text-[1.6rem] leading-tight font-semibold tracking-tight">{title}</h1>
        {sub && <p className="mt-1 text-fg-2">{sub}</p>}
      </div>
      {aside}
    </div>
  );
}
