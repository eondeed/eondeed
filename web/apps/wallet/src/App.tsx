import { LinkProvider, Mark, type LinkProps } from "@eondeed/ui";
import { useState } from "react";
import { Route, Routes } from "react-router";
import { useM } from "./i18n";
import { DragStrip } from "./kit";
import { OverlayProvider, useExplorer } from "./overlay";
import { AccountsPage } from "./pages/Accounts";
import { AssetsPage } from "./pages/Assets";
import { BookPage } from "./pages/Book";
import { DocsPage } from "./pages/Docs";
import { Onboarding, Unlock } from "./pages/Gate";
import { OverviewPage } from "./pages/Overview";
import { SettingsPage } from "./pages/Settings";
import { Shell } from "./shell";
import { useWallet } from "./store";

/** 组件库里的链接（流转路线上的地址和交易）在钱包里都指向区块浏览器。 */
function ExplorerLink({ href, children, ...rest }: LinkProps) {
  const explore = useExplorer();
  return (
    <a
      {...rest}
      href={href}
      onClick={(e) => {
        e.preventDefault();
        explore(href);
      }}
      // 中键和按住修饰键的点击也不让窗口自己跳走。
      onAuxClick={(e) => e.preventDefault()}
    >
      {children}
    </a>
  );
}

export function Fatal({ title, detail }: { title: string; detail: string }) {
  return (
    <div role="alert" className="grid h-full place-items-center p-8">
      <DragStrip />
      <div className="max-w-md text-center">
        <div className="mx-auto w-fit">
          <Mark size={64} />
        </div>
        <h1 className="mt-5 text-xl font-semibold tracking-tight">{title}</h1>
        <p className="selectable mt-2 text-fg-2">{detail}</p>
      </div>
    </div>
  );
}

export function App() {
  const m = useM();
  const { accounts, active, dead } = useWallet();
  // 第一次用：建完账户还要走完备份那一步，才进主界面。
  const [firstRun, setFirstRun] = useState(accounts.length === 0);

  if (dead) return <Fatal title={m.fatal.backendExited} detail={m.fatal.backendExitedDetail} />;
  if (firstRun || accounts.length === 0) return <Onboarding onDone={() => setFirstRun(false)} />;
  if (!active) return <Unlock />;
  return (
    <LinkProvider value={ExplorerLink}>
      <OverlayProvider>
        <Routes>
          <Route element={<Shell />}>
            <Route index element={<OverviewPage />} />
            <Route path="accounts" element={<AccountsPage />} />
            <Route path="assets" element={<AssetsPage />} />
            <Route path="docs" element={<DocsPage />} />
            <Route path="book" element={<BookPage />} />
            <Route path="settings" element={<SettingsPage />} />
            <Route path="*" element={<OverviewPage />} />
          </Route>
        </Routes>
      </OverlayProvider>
    </LinkProvider>
  );
}
