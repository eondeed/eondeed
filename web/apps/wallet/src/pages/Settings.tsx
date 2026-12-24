import type { Lang } from "@eondeed/sdk";
import { Segmented, useLang } from "@eondeed/ui";
import { useState, type ReactNode } from "react";
import { useM } from "../i18n";
import { errorText, FormField, Notice, PageHead, pickText, Section } from "../kit";
import { useWallet } from "../store";
import type { Settings } from "../types";

const LOCK_MINUTES = [5, 10, 30, 0];

const isUrl = (s: string) => /^https?:\/\/[^\s/]+(:\d+)?(\/\S*)?$/.test(s);

/** 一行设置：左边是名字，右边是控件。 */
function SettingRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-14 flex-wrap items-center justify-between gap-x-6 gap-y-2 px-5 py-3">
      <span>{label}</span>
      {children}
    </div>
  );
}

export function SettingsPage() {
  const m = useM();
  const lang = useLang();
  const { settings, saveSettings, changeLang, head, info, toast } = useWallet();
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
    <div className="max-w-3xl">
      <PageHead title={m.settings.title} />
      <div className="grid gap-8">
        <Section title={m.settings.general}>
          <div className="divide-y divide-line">
            <SettingRow label={m.settings.language}>
              <Segmented<Lang>
                label={m.settings.language}
                value={lang}
                onChange={changeLang}
                options={[
                  { value: "zh", label: "中文" },
                  { value: "en", label: "English" },
                ]}
              />
            </SettingRow>
            <SettingRow label={m.settings.theme}>
              <Segmented
                label={m.settings.theme}
                value={settings.theme}
                onChange={(v) => void save({ theme: v })}
                options={[
                  { value: "dark", label: m.settings.dark },
                  { value: "light", label: m.settings.light },
                ]}
              />
            </SettingRow>
            <SettingRow label={m.settings.autoLock}>
              <Segmented
                label={m.settings.autoLock}
                value={String(settings.auto_lock_minutes)}
                onChange={(v) => void save({ auto_lock_minutes: Number(v) })}
                options={LOCK_MINUTES.map((n) => ({ value: String(n), label: n ? m.common.minutes(n) : m.settings.never }))}
              />
            </SettingRow>
          </div>
        </Section>

        <Section title={m.settings.network} pad>
          <div className="grid gap-4">
            <FormField label={m.settings.rpc} error={rpc && !isUrl(rpc) ? m.settings.urlInvalid : undefined}>
              <input value={rpc} onChange={(e) => setRpc(e.target.value.trim())} spellCheck={false} aria-invalid={!!rpc && !isUrl(rpc)} className="input font-mono text-[0.86rem]" />
            </FormField>
            <FormField label={m.settings.explorer} error={explorer && !isUrl(explorer) ? m.settings.urlInvalid : undefined}>
              <input value={explorer} onChange={(e) => setExplorer(e.target.value.trim())} spellCheck={false} aria-invalid={!!explorer && !isUrl(explorer)} className="input font-mono text-[0.86rem]" />
            </FormField>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="min-w-0 flex-1 text-sm text-fg-2" aria-live="polite">
                {head?.connected && head.status
                  ? m.settings.connected(head.status.chain_id, head.status.height, head.status.validators)
                  : head
                    ? pickText(head.error, head.error_en) || m.settings.offline
                    : m.settings.connecting}
              </p>
              <button
                type="button"
                className="btn btn-primary"
                disabled={!dirty || !isUrl(rpc) || !isUrl(explorer) || busy}
                onClick={() => void save({ rpc_url: rpc, explorer_url: explorer }, m.settings.saved)}
              >
                {m.common.save}
              </button>
            </div>
          </div>
        </Section>

        <Section title={m.settings.demo} pad>
          <label className="flex items-start gap-3">
            <input type="checkbox" checked={settings.omit_slhdsa} onChange={(e) => void save({ omit_slhdsa: e.target.checked })} className="mt-1 size-4 shrink-0 accent-[var(--text)]" />
            <span>
              {m.settings.omit}
              <span className="mt-0.5 block text-sm text-fg-2">{m.settings.omitHint}</span>
            </span>
          </label>
          {settings.omit_slhdsa && (
            <div className="mt-4">
              <Notice tone="warn">{m.settings.omitOn}</Notice>
            </div>
          )}
        </Section>

        <Section title={m.settings.about}>
          <SettingRow label={m.settings.home}>
            <span className="selectable min-w-0 font-mono text-[0.86rem] break-all text-fg-2">{info.home}</span>
          </SettingRow>
        </Section>
      </div>
    </div>
  );
}
