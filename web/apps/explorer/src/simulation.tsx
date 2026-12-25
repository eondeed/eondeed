import type { AssetDetail } from "@eondeed/sdk";
import { FlaskConical } from "lucide-react";
import { useM } from "./i18n";
import { zh } from "./i18n/zh";
import { Field, Fields, Section } from "./layout";

type Unit = keyof ReturnType<typeof zh.simulation.units>;

// 只认浏览器后端在当前记录上给出的标识，不能根据交易对方或仓单持有人推断。
export function isSimulated(record?: object): record is { simulation: true; simulation_summary?: unknown } {
  return !!record && "simulation" in record && record.simulation === true;
}

export function SimulationBadge({ record, account = false }: { record?: object; account?: boolean }) {
  const m = useM().simulation;
  if (!isSimulated(record)) return null;
  return (
    <span className="inline-flex items-center gap-1 rounded-chip border border-warn/30 bg-warn/10 px-1.5 py-0.5 font-sans text-xs font-medium tracking-normal whitespace-nowrap text-warn">
      <FlaskConical aria-hidden size={13} />
      {account ? m.account : m.badge}
    </span>
  );
}

function validText(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.trim() === value &&
    Array.from(value).length <= 120 && !/[\p{Cc}\p{Cf}\u2028\u2029\ufffd<>]/u.test(value);
}

/** 后端已匹配链、资产 ID 和资料承诺。这里只认约定的公开字段，有一项不对就当作没有摘要。 */
export function simulationSummary(asset: AssetDetail) {
  if (!isSimulated(asset)) return undefined;
  const summary = asset.simulation_summary;
  if (!summary || typeof summary !== "object") return undefined;
  const { source, name, spec, quantity, unit } = summary as Record<string, unknown>;
  if (
    (source !== "ai" && source !== "local") ||
    !validText(name) || !validText(spec) ||
    typeof quantity !== "string" || !/^(0|[1-9]\d{0,14})(\.\d{1,6})?$/.test(quantity) || !/[1-9]/.test(quantity) ||
    typeof unit !== "string" || !Object.hasOwn(zh.simulation.units(true), unit)
  ) return undefined;
  return { source, name, spec, quantity, unit: unit as Unit } as const;
}

// 货物资料是编的，和下面的链上记录分成两段。数量照原样显示，不损失精度。
export function SimulationSummary({ asset }: { asset: AssetDetail }) {
  const m = useM().simulation;
  const s = simulationSummary(asset);
  if (!s) return null;
  return (
    <Section tone="band" title={m.summary} aside={m.source[s.source]}>
      <Fields>
        <Field label={m.goods}>
          <bdi className="wrap-anywhere">{s.name}</bdi>
        </Field>
        <Field label={m.spec}>
          <bdi className="wrap-anywhere">{s.spec}</bdi>
        </Field>
        <Field label={m.quantity}>
          <span className="num">{s.quantity} {m.units(/^1(\.0+)?$/.test(s.quantity))[s.unit]}</span>
        </Field>
      </Fields>
      <p className="lede mt-6">{m.note}</p>
    </Section>
  );
}
