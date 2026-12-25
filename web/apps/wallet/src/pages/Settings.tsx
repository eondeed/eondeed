import type { Lang } from "@eondeed/sdk";
import { Segmented, useLang } from "@eondeed/ui";
import { useId, useState, type ReactNode } from "react";
import { useM } from "../i18n";
import { errorText, FieldError, Notice, PageHead, pickText, Section } from "../kit";
import { useWallet } from "../store";
import type { Settings } from "../types";

const LOCK_MINUTES = [5, 10, 30, 0];

const isUrl = (s: string) => /^https?:\/\/[^\s/]+(:\d+)?(\/\S*)?$/.test(s);

/** 一行设置：左边是名字，右边是控件。 */
function SettingRow({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div>
      <div className="text-fg-2">{label}</div>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

/** 填网址的一行，填错时才说话。 */
function UrlRow({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  const m = useM();
  const id = useId();
  const bad = !!value && !isUrl(value);
  return (
    <SettingRow label={<label htmlFor={id}>{label}</label>}>
      <input id={id} value={value} onChange={(e) => onChange(e.target.value.trim())} spellCheck={false} aria-invalid={bad} className="input max-w-xl font-mono text-[0.92em]" />
      {bad && <FieldError>{m.settings.urlInvalid}</FieldError>}
    </SettingRow>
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
    <>
      <PageHead title={m.settings.title} />
      <Section title={m.settings.general}>
        <div className="fields fields-controls">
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

      <Section band title={m.settings.network}>
        <div className="fields fields-controls">
          <UrlRow label={m.settings.rpc} value={rpc} onChange={setRpc} />
          <UrlRow label={m.settings.explorer} value={explorer} onChange={setExplorer} />
          <SettingRow label={m.settings.state}>
            <div className="flex max-w-xl flex-wrap items-center justify-between gap-x-6 gap-y-3">
              <p className="min-w-0 flex-1" aria-live="polite">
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
          </SettingRow>
        </div>
      </Section>

      <Section title={m.settings.demo}>
        <label className="flex w-fit items-start gap-3">
          <input type="checkbox" checked={settings.omit_slhdsa} onChange={(e) => void save({ omit_slhdsa: e.target.checked })} className="mt-[0.3em] size-4 shrink-0 accent-[var(--text)]" />
          <span>
            {m.settings.omit}
            <span className="mt-0.5 block text-fg-2">{m.settings.omitHint}</span>
          </span>
        </label>
        {settings.omit_slhdsa && (
          <div className="mt-5">
            <Notice tone="warn">{m.settings.omitOn}</Notice>
          </div>
        )}
      </Section>

      <Section band title={m.settings.about}>
        <div className="fields">
          <SettingRow label={m.settings.home}>
            <span className="selectable font-mono text-[0.92em] break-all">{info.home}</span>
          </SettingRow>
        </div>
      </Section>
    </>
  );
}
