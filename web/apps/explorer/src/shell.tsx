import { apiErrorText, shortHash, type SearchMatch } from "@eondeed/sdk";
import { cx, LangSwitch, Logo, Mark, ThemeToggle, useTheme } from "@eondeed/ui";
import { Search } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { MOCK, useApi, useLive } from "./api";
import { chooseLang, useM } from "./i18n";
import { to, toSearchHit } from "./routes";

const NAV = [
  { href: to.home(), key: "home", end: true },
  { href: to.blocks(), key: "blocks" },
  { href: to.txs(), key: "txs" },
  { href: to.assets(), key: "assets" },
  { href: to.validators(), key: "validators" },
  { href: to.nodes(), key: "nodes" },
  { href: to.params(), key: "params" },
] as const;

function SearchBox() {
  const m = useM().shell;
  const api = useApi();
  const navigate = useNavigate();
  const location = useLocation();
  const listId = useId();
  const [q, setQ] = useState("");
  const [matches, setMatches] = useState<SearchMatch[]>([]);
  // 没搜到时是 {}，出错时带着错误。存原始错误而不存文字，切换语言才会跟着变。
  const [problem, setProblem] = useState<{ error?: unknown } | null>(null);
  const message = problem && (problem.error === undefined ? m.searchNone : apiErrorText(problem.error));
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
    setProblem(null);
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
        setProblem({});
        setOpen(true);
      }
    } catch (err) {
      setProblem({ error: err });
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
        aria-label={m.search}
        aria-controls={listId}
        placeholder={m.searchPlaceholder}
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
              {matches.map((hit) => (
                <li key={hit.kind + hit.ref}>
                  <Link
                    to={toSearchHit(hit.kind, hit.ref)}
                    className="flex items-center gap-3 px-4 py-2 text-sm hover:bg-line"
                  >
                    <span className="min-w-8 shrink-0 text-fg-2">{m.kind[hit.kind]}</span>
                    <span className="truncate font-mono text-[0.86em]">
                      {hit.kind === "block" ? m.atHeight(Number(hit.ref)) : shortHash(hit.ref, 20, 12)}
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
  const m = useM().shell;
  const { connected } = useLive();
  return (
    <span className="inline-flex items-center gap-1.5 text-sm whitespace-nowrap text-fg-2" role="status">
      <span aria-hidden className={cx("size-1.5 rounded-full", connected ? "bg-ok" : "bg-warn")} />
      {connected ? m.live : m.reconnecting}
    </span>
  );
}

export function Shell() {
  const m = useM().shell;
  const [theme, setTheme] = useTheme();
  useEffect(() => {
    document.title = m.docTitle;
  }, [m]);
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="sticky top-0 z-10 border-b border-line bg-ink/85 backdrop-blur-md">
        <div className="mx-auto flex max-w-[1240px] items-center gap-4 px-5 py-3">
          <Link to={to.home()} className="flex shrink-0 items-center" aria-label={m.home}>
            <Logo height={26} className="max-md:hidden" />
            <Mark size={26} className="md:hidden" />
          </Link>
          <div className="flex flex-1 justify-center">
            <SearchBox />
          </div>
          <div className="flex shrink-0 items-center gap-3">
            <span className="max-sm:hidden">
              <LiveDot />
            </span>
            <LangSwitch onChange={chooseLang} />
            <ThemeToggle theme={theme} onChange={setTheme} />
          </div>
        </div>
        <nav aria-label={m.mainNav} className="mx-auto max-w-[1240px] overflow-x-auto px-3">
          <ul className="flex gap-1">
            {NAV.map((n) => (
              <li key={n.href}>
                <NavLink
                  to={n.href}
                  end={"end" in n}
                  className={({ isActive }) =>
                    cx(
                      "block border-b-2 px-3 pt-1 pb-2.5 text-sm whitespace-nowrap transition-colors",
                      isActive ? "border-fg text-fg" : "border-transparent text-fg-2 hover:text-fg",
                    )
                  }
                >
                  {m.nav[n.key]}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
      </header>
      {MOCK && (
        <p role="note" className="border-b border-warn/30 bg-warn/10 px-5 py-2 text-center text-sm">
          {m.mock}
        </p>
      )}
      <main className="mx-auto w-full max-w-[1240px] min-w-0 flex-1 px-5 py-7">
        <Outlet />
      </main>
      <footer className="border-t border-line px-5 py-5 text-center text-sm text-fg-3">
        {m.footer}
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
