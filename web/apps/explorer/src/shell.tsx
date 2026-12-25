import { apiErrorText, shortHash, type SearchMatch } from "@eondeed/sdk";
import { cx, LangSwitch, Logo, StatusPill, ThemeToggle, useTheme } from "@eondeed/ui";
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

const SITE_URL = "https://www.eondeed.com";

/** 搜索框。首页的放在首屏里，大一号；别的页面放在顶栏里。 */
export function SearchBox({ large = false }: { large?: boolean }) {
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
    <form ref={box} onSubmit={submit} role="search" className={cx("relative w-full", !large && "md:max-w-md")}>
      <Search aria-hidden className={cx("pointer-events-none absolute top-1/2 -translate-y-1/2 text-fg-2", large ? "left-5 size-6" : "left-3.5 size-4.5")} />
      <input
        value={q}
        onChange={(e) => setQ(e.target.value)}
        onFocus={() => (matches.length > 0 || message) && setOpen(true)}
        onKeyDown={(e) => e.key === "Escape" && setOpen(false)}
        aria-label={m.search}
        aria-controls={listId}
        placeholder={large ? m.searchPlaceholder : m.searchShort}
        spellCheck={false}
        autoComplete="off"
        className={cx(
          "w-full rounded-control border border-line-strong bg-sunken placeholder:text-fg-3",
          large ? "h-[3.75rem] pr-5 pl-14 sm:text-xl" : "h-11 pr-3 pl-11",
        )}
      />
      {open && (matches.length > 0 || message) && (
        <div
          id={listId}
          className="absolute top-full left-0 z-20 mt-1.5 w-full min-w-[min(24rem,100%)] animate-fade-in overflow-hidden rounded-control border border-line-strong bg-raised shadow-panel"
        >
          {message && <p className="px-5 py-3.5 text-fg-2">{message}</p>}
          {matches.length > 0 && (
            <ul>
              {matches.map((hit) => (
                <li key={hit.kind + hit.ref}>
                  <Link
                    to={toSearchHit(hit.kind, hit.ref)}
                    className="flex items-baseline gap-4 px-5 py-2.5 hover:bg-line"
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

/** 和后端的推送连接。通着时只在首页显示“实时”，断了在每一页的顶栏都提示。 */
export function LiveStatus() {
  const m = useM().shell;
  const { connected } = useLive();
  return <StatusPill tone={connected ? "ok" : "warn"}>{connected ? m.live : m.reconnecting}</StatusPill>;
}

function Header() {
  const m = useM().shell;
  const [theme, setTheme] = useTheme();
  const { connected } = useLive();
  const { pathname } = useLocation();
  const home = pathname === to.home();
  const nav = useRef<HTMLElement>(null);

  // 手机上导航比屏幕宽，换页后把当前项滚到中间。
  useEffect(() => {
    const list = nav.current;
    const current = list?.querySelector('[aria-current="page"]');
    if (!list || !current) return;
    const a = list.getBoundingClientRect();
    const b = current.getBoundingClientRect();
    list.scrollLeft += b.left + b.width / 2 - (a.left + a.width / 2);
  }, [pathname, m]);

  return (
    <header className="header">
      <Link to={to.home()} className="header-logo flex w-fit items-center" aria-label={m.home}>
        <Logo height={33} className="max-sm:h-[1.6rem] max-sm:w-auto" />
      </Link>
      {!home && (
        <div className="header-search">
          <SearchBox />
        </div>
      )}
      <nav ref={nav} aria-label={m.mainNav} className="header-nav">
        <ul>
          {NAV.map((n) => (
            <li key={n.href}>
              <NavLink to={n.href} end={"end" in n} className="nav-link">
                {m.nav[n.key]}
              </NavLink>
            </li>
          ))}
        </ul>
      </nav>
      <div className="header-tools flex items-center gap-2">
        <span role="status" className={cx(!connected && "mr-2 max-sm:sr-only")}>
          {!connected && !home && <LiveStatus />}
        </span>
        <LangSwitch onChange={chooseLang} />
        <ThemeToggle theme={theme} onChange={setTheme} />
      </div>
    </header>
  );
}

function Footer() {
  const m = useM().shell;
  return (
    <footer className="mt-auto flex flex-wrap items-center gap-x-12 gap-y-6 px-(--pad) py-12">
      <Logo height={36} />
      <nav aria-label={m.footerLinks}>
        <ul className="flex flex-wrap gap-x-7 gap-y-2 text-fg-2">
          {(
            [
              [SITE_URL, m.site],
              [`${SITE_URL}/#download`, m.wallet],
              [`${SITE_URL}/faucet`, m.faucet],
            ] as const
          ).map(([href, label]) => (
            <li key={href}>
              <a href={href} className="transition-colors hover:text-fg">
                {label}
              </a>
            </li>
          ))}
        </ul>
      </nav>
      <p className="max-w-[44ch] text-sm text-fg-2 lg:ml-auto">{m.footer}</p>
    </footer>
  );
}

export function Shell() {
  const m = useM().shell;
  useEffect(() => {
    document.title = m.docTitle;
  }, [m]);
  return (
    <div className="flex min-h-dvh flex-col">
      <a href="#main" className="skip-link">
        {m.skip}
      </a>
      <Header />
      {MOCK && (
        <p role="note" className="border-b border-warn/30 bg-warn/10 px-5 py-2 text-center text-sm">
          {m.mock}
        </p>
      )}
      <main id="main" className="w-full min-w-0 flex-1">
        <Outlet />
      </main>
      <Footer />
    </div>
  );
}
