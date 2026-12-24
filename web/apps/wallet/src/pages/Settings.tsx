import { formatInt } from "@eondeed/sdk";
import { Panel, Segmented } from "@eondeed/ui";
import { useState } from "react";
import { errorText, FormField, Notice } from "../kit";
import { useWallet } from "../store";
import type { Settings } from "../types";

const LOCK_OPTIONS = [
  { value: "5", label: "5 分钟" },
  { value: "10", label: "10 分钟" },
  { value: "30", label: "30 分钟" },
  { value: "0", label: "不自动上锁" },
] as const;

const isUrl = (s: string) => /^https?:\/\/[^\s/]+(:\d+)?(\/\S*)?$/.test(s);

export function SettingsPage() {
  const { settings, saveSettings, head, info, toast, t } = useWallet();
  const [rpc, setRpc] = useState(settings.rpc_url);
  const [explorer, setExplorer] = useState(settings.explorer_url);
  const [busy, setBusy] = useState(false);
  const dirty = rpc !== settings.rpc_url || explorer !== settings.explorer_url;

  async function save(patch: Partial<Settings>, done?: string) {
    setBusy(true);
    try {
      await saveSettings(patch);
      if (done) toast("ok", done);
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="grid max-w-3xl gap-5">
      <Panel title="节点">
        <div className="grid gap-4">
          <FormField label="节点的 RPC 地址" error={rpc && !isUrl(rpc) ? "写成 http://主机:端口 的样子" : undefined} hint="钱包从这个节点读余额和仓单，交易也提交给它。">
            <input value={rpc} onChange={(e) => setRpc(e.target.value.trim())} spellCheck={false} aria-invalid={!!rpc && !isUrl(rpc)} className="input font-mono text-[0.86rem]" />
          </FormField>
          <FormField label="区块浏览器的地址" error={explorer && !isUrl(explorer) ? "写成 http://主机:端口 的样子" : undefined} hint="“在浏览器中查看”会打开这个地址下的页面。">
            <input value={explorer} onChange={(e) => setExplorer(e.target.value.trim())} spellCheck={false} aria-invalid={!!explorer && !isUrl(explorer)} className="input font-mono text-[0.86rem]" />
          </FormField>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-fg-2" aria-live="polite">
              {head?.connected && head.status
                ? `已连接：链 ${head.status.chain_id}，高度 ${formatInt(head.status.height)}，${head.status.validators} 个验证者。`
                : head
                  ? `连不上节点：${head.error ?? "没有回应"}`
                  : "正在连接节点"}
            </p>
            <button type="button" className="btn btn-primary" disabled={!dirty || !isUrl(rpc) || !isUrl(explorer) || busy} onClick={() => void save({ rpc_url: rpc, explorer_url: explorer }, "节点设置已保存。")}>
              保存
            </button>
          </div>
        </div>
      </Panel>

      <Panel title="安全">
        <div className="flex items-center justify-between gap-6 max-md:flex-wrap">
          <div className="min-w-0">
            <p>闲置自动上锁</p>
            <p className="mt-0.5 text-sm text-fg-2">这么久没有操作，钱包就把内存里解开的私钥清掉，再用要重新输口令。</p>
          </div>
          <Segmented label="闲置自动上锁" value={String(settings.auto_lock_minutes) as (typeof LOCK_OPTIONS)[number]["value"]} onChange={(v) => void save({ auto_lock_minutes: Number(v) })} options={LOCK_OPTIONS} />
        </div>
      </Panel>

      <Panel title="外观">
        <div className="flex items-center justify-between gap-6 max-md:flex-wrap">
          <div className="min-w-0">
            <p>主题</p>
            <p className="mt-0.5 text-sm text-fg-2">投影时用浅色看得更清楚。</p>
          </div>
          <Segmented
            label="主题"
            value={settings.theme}
            onChange={(v) => void save({ theme: v })}
            options={[
              { value: "dark", label: "深色" },
              { value: "light", label: "浅色" },
            ]}
          />
        </div>
      </Panel>

      <Panel title="实验功能">
        <label className="flex items-start gap-3">
          <input type="checkbox" checked={settings.omit_slhdsa} onChange={(e) => void save({ omit_slhdsa: e.target.checked })} className="mt-1 size-4 accent-[var(--slhdsa)]" />
          <span>
            转让和核销双签仓单时，省略 SLH-DSA 签名
            <span className="mt-0.5 block text-sm text-fg-2">用来演示：少了仓单要求的签名，节点会拒绝这笔交易。平时不要打开。</span>
          </span>
        </label>
        {settings.omit_slhdsa && (
          <div className="mt-4">
            <Notice tone="warn">已打开。在关掉之前，双签仓单的转让和核销都会被节点拒绝。</Notice>
          </div>
        )}
      </Panel>

      <Panel title="关于">
        <dl className="grid gap-2 text-sm">
          <div className="grid grid-cols-[7rem_1fr] gap-3">
            <dt className="text-fg-2">数据目录</dt>
            <dd className="selectable font-mono text-[0.8rem] break-all">{info.home}</dd>
          </div>
          <div className="grid grid-cols-[7rem_1fr] gap-3">
            <dt className="text-fg-2">里面有什么</dt>
            <dd className="text-fg-2">加密的密钥文件、仓单资料包、地址簿、活动记录和这些设置。</dd>
          </div>
          {t.kind === "mock" && (
            <div className="grid grid-cols-[7rem_1fr] gap-3">
              <dt className="text-fg-2">运行方式</dt>
              <dd className="text-fg-2">演示：没有连接钱包后台。</dd>
            </div>
          )}
        </dl>
      </Panel>
    </div>
  );
}
