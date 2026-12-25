import { timeAgo, type AssetStatus, type AssetStep } from "@eondeed/sdk";
import { CircleCheckBig } from "lucide-react";
import type { ReactNode } from "react";
import { AppLink, cx } from "./core";
import { useMessages } from "./i18n";
import { AddressTag } from "./identity";
import { SigAlgChip } from "./signature";
import { uiText } from "./text";

/**
 * 仓单的流转路线：发行人 → 持有人 → …… →（核销）。
 * 每一段线是一笔交易。只带 ML-DSA-44 的是墨蓝灰，加了 SLH-DSA 的是朱红。
 *
 * 容器够宽时横着排，一行放不下就折到下一行；容器窄（手机、侧边抽屉）时竖着排。
 */
export function RouteLine({
  issuer,
  steps,
  status,
  now,
  addressHref,
  txHref,
  addressLabel,
}: {
  issuer: string;
  steps: AssetStep[];
  status: AssetStatus;
  now?: number;
  addressHref: (a: string) => string;
  txHref: (id: string) => string;
  /** 给地址配一个名字（钱包里是本机账户名或地址簿里的名字）。 */
  addressLabel?: (a: string) => ReactNode;
}) {
  const m = useMessages(uiText);
  const last = steps[steps.length - 1];
  return (
    <div className="@container">
    <ol className="flex flex-col @3xl:flex-row @3xl:flex-wrap @3xl:gap-y-6">
      <li className="@3xl:flex @3xl:items-start">
        <Stop role={m.issuer}>
          <AddressTag address={issuer} href={addressHref(issuer)} label={addressLabel?.(issuer)} />
        </Stop>
      </li>
      {steps.map((s) => {
        const dual = s.sig_algs.length >= 2;
        const current = s === last && status === "active";
        return (
          <li key={s.txid} className="@3xl:flex @3xl:max-w-[26rem] @3xl:min-w-[19rem] @3xl:flex-1 @3xl:items-start">
            {/* 一段路：线，加上这笔交易的说明 */}
            <div className="flex gap-3 py-1 pl-4 @3xl:min-w-36 @3xl:flex-1 @3xl:flex-col @3xl:gap-1.5 @3xl:px-0 @3xl:py-0 @3xl:pt-px">
              <span
                aria-hidden
                className={cx(
                  "w-[3px] shrink-0 rounded-full @3xl:order-2 @3xl:h-[3px] @3xl:w-full",
                  dual ? "bg-slhdsa" : "bg-mldsa",
                )}
              />
              <div className="min-w-0 py-2.5 @3xl:contents">
                <p className="text-sm whitespace-nowrap @3xl:order-1 @3xl:px-3" title={m.versionAfter(s.version)}>
                  <AppLink href={txHref(s.txid)} className="link font-medium">
                    {m.verb[s.type]}
                  </AppLink>
                  <span className="ml-2 text-fg-3">{timeAgo(s.time_ms, now)}</span>
                </p>
                <div className="mt-1 flex flex-wrap items-baseline gap-x-3 gap-y-0.5 @3xl:order-3 @3xl:mt-0 @3xl:flex-col @3xl:px-3">
                  {s.sig_algs.map((a) => (
                    <SigAlgChip key={a} alg={a} showBytes={false} />
                  ))}
                  <span className="num text-sm text-fg-3">{m.total(s.size)}</span>
                </div>
              </div>
            </div>
            {s.type === "REDEEM" ? (
              <Stop role={m.end}>
                <span className="inline-flex items-center gap-2 text-fg-2">
                  <CircleCheckBig aria-hidden size={18} />
                  {m.redeemed}
                </span>
              </Stop>
            ) : (
              <Stop role={current ? m.currentHolder : m.holder} current={current}>
                <AddressTag address={s.to as string} href={addressHref(s.to as string)} label={addressLabel?.(s.to as string)} />
              </Stop>
            )}
          </li>
        );
      })}
    </ol>
    </div>
  );
}

function Stop({ role, current = false, children }: { role: string; current?: boolean; children: ReactNode }) {
  return (
    <div
      className={cx(
        "w-fit shrink-0 rounded-control border px-3 py-2",
        current ? "border-line-strong bg-raised" : "border-line bg-sunken",
      )}
    >
      <p className="text-xs text-fg-3">{role}</p>
      <div className="mt-0.5">{children}</div>
    </div>
  );
}
