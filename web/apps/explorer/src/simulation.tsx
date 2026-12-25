import type { AssetDetail } from "@eondeed/sdk";
import { Panel } from "@eondeed/ui";
import { FlaskConical } from "lucide-react";
import { useM } from "./i18n";

// 只认浏览器后端在当前记录上给出的标识，不能根据交易对方或仓单持有人推断。
export function isSimulated(record?: object): record is { simulation: true; simulation_summary?: unknown } {
  return !!record && "simulation" in record && record.simulation === true;
}

export function SimulationBadge({ record, account = false }: { record?: object; account?: boolean }) {
  const m = useM().simulation;
  if (!isSimulated(record)) return null;
  return (
    <span className="inline-flex items-center gap-1 rounded-chip border border-warn/30 bg-warn/10 px-1.5 py-0.5 text-xs font-medium tracking-normal whitespace-nowrap text-warn">
      <FlaskConical aria-hidden size={13} />
      {account ? m.account : m.badge}
    </span>
  );
}

function validText(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.trim() === value &&
    Array.from(value).length <= 120 && !/[\p{Cc}\p{Cf}\u2028\u2029\ufffd<>]/u.test(value);
}

// 后端已匹配链、资产 ID 和资料承诺。这里只展示约定的公开字段，保留原始数量精度。
export function SimulationSummary({ asset }: { asset: AssetDetail }) {
  const m = useM().simulation;
  if (!isSimulated(asset)) return null;
  const summary = asset.simulation_summary;
  if (!summary || typeof summary !== "object") return null;
  const { source, name, spec, quantity, unit } = summary as Record<string, unknown>;
  if (
    (source !== "ai" && source !== "local") ||
    !validText(name) || !validText(spec) ||
    typeof quantity !== "string" || !/^(0|[1-9]\d{0,14})(\.\d{1,6})?$/.test(quantity) || !/[1-9]/.test(quantity)
  ) return null;
  const units = m.units(/^1(\.0+)?$/.test(quantity));
  if (typeof unit !== "string" || !Object.hasOwn(units, unit)) return null;
  return (
    <Panel title={m.summary} aside={m.source[source]}>
      <dl className="grid gap-x-6 gap-y-3 wrap-anywhere sm:grid-cols-[1fr_1.5fr_1fr]">
        <div>
          <dt className="text-sm text-fg-2">{m.goods}</dt>
          <dd className="mt-1"><bdi>{name}</bdi></dd>
        </div>
        <div>
          <dt className="text-sm text-fg-2">{m.spec}</dt>
          <dd className="mt-1"><bdi>{spec}</bdi></dd>
        </div>
        <div>
          <dt className="text-sm text-fg-2">{m.quantity}</dt>
          <dd className="num mt-1">{quantity} {units[unit as keyof typeof units]}</dd>
        </div>
      </dl>
      <p className="mt-4 border-t border-line pt-3 text-sm text-fg-2">{m.note}</p>
    </Panel>
  );
}
