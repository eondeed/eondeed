import { CourseIdentity, cx, LangSwitch, Logo, StatusPill, ThemeToggle, useTheme } from "@eondeed/ui";
import { useEffect, useLayoutEffect, useRef } from "react";
import { Link, Outlet, useLocation, useNavigationType } from "react-router";
import { MOCK, useLive } from "./api";
import { chooseLang, useM } from "./i18n";
import { to } from "./routes";
import { SearchBox } from "./search";

const NAV = [
  { href: to.home(), key: "home" },
  { href: to.blocks(), key: "blocks" },
  { href: to.txs(), key: "txs" },
  { href: to.assets(), key: "assets" },
  { href: to.validators(), key: "validators" },
  { href: to.nodes(), key: "nodes" },
  { href: to.params(), key: "params" },
] as const;

const SITE_URL = "https://www.eondeed.com";

/** 和后端的推送连接。通着时只在首页显示“实时”，断了在每一页的顶栏都提示。 */
export function LiveStatus() {
  const m = useM().shell;
  const { connected } = useLive();
  return <StatusPill tone={connected ? "ok" : "warn"}>{connected ? m.live : m.reconnecting}</StatusPill>;
}

function Header() {
  const m = useM().shell;
  const [theme, setTheme] = useTheme();
  const { pathname } = useLocation();
  const home = pathname === to.home();
  const section = pathname.match(/^\/(block|tx|asset)\//)?.[1];
  const nav = useRef<HTMLElement>(null);

  // 手机上导航比屏幕宽，换页后把当前项滚到中间。
  useEffect(() => {
    const list = nav.current;
    const current = list?.querySelector("[aria-current]");
    if (!list || !current) return;
    const resize = new ResizeObserver(() => {
      const a = list.getBoundingClientRect();
      const b = current.getBoundingClientRect();
      list.scrollLeft += b.left + b.width / 2 - (a.left + a.width / 2);
    });
    resize.observe(list);
    return () => resize.disconnect();
  }, [pathname, m]);

  return (
    <header className={cx("header", home && "header-home")}>
      <Link to={to.home()} className="header-logo flex w-fit items-center" aria-label={m.home}>
        <Logo height={33} className="max-sm:h-[1.5rem] max-sm:w-auto" />
      </Link>
      <CourseIdentity className="header-course" />
      {!home && (
        <div className="header-search">
          <SearchBox key={pathname} />
        </div>
      )}
      <nav ref={nav} aria-label={m.mainNav} className="header-nav">
        <ul>
          {NAV.map((n) => (
            <li key={n.href}>
              <Link to={n.href} aria-current={pathname === n.href ? "page" : section && section + "s" === n.key ? "location" : undefined} className="nav-link">
                {m.nav[n.key]}
              </Link>
            </li>
          ))}
        </ul>
      </nav>
      <div className="header-tools flex items-center gap-2">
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
  const { pathname } = useLocation();
  const { connected } = useLive();
  const navigation = useNavigationType();
  useLayoutEffect(() => {
    if (navigation === "PUSH") window.scrollTo(0, 0);
  }, [pathname, navigation]);
  useEffect(() => {
    document.title = m.docTitle;
  }, [m]);
  return (
    <div className="flex min-h-dvh flex-col">
      <a href="#main" className="skip-link">
        {m.skip}
      </a>
      <Header />
      {!connected && pathname !== to.home() && (
        <p role="status" className="bg-warn/10 px-4 py-1 text-center">
          <LiveStatus />
        </p>
      )}
      {MOCK && (
        <p role="note" title={m.mock} className="border-b border-warn/20 bg-warn/10 px-4 py-1 text-center text-sm text-warn">
          {m.demo}
        </p>
      )}
      <main id="main" className="w-full min-w-0 flex-1">
        <Outlet />
      </main>
      <Footer />
    </div>
  );
}
