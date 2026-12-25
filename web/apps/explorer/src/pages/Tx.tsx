import {
  ApiError,
  apiErrorText,
  formatAmount,
  formatBytes,
  formatInt,
  formatTime,
  retentionLabel,
  sigAlg,
  timeAgo,
  sigAlgRole,
  txTypeLabel,
  type TxDetail,
} from "@eondeed/sdk";
import { AddressTag, HashText, Skeleton, StatusPill, TierBadge, TxTypeTag } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { useApi, useNow } from "../api";
import { useM } from "../i18n";
import { BytesBar, Empty, Failed, Field, Fields, Loading, PageTitle, Section } from "../layout";
import { to } from "../routes";
import { SimulationBadge } from "../simulation";

export function TxPage() {
  const { common, tx: m } = useM();
  const { id = "" } = useParams();
  const api = useApi();
  const now = useNow();
  // 还在交易池里的交易要跟着新区块刷新，所以键不放进“不会再变”的那一组。
  const q = useQuery({
    queryKey: ["tx-detail", id],
    queryFn: () => api.tx(id),
  });

  if (q.isError) {
    const missing = q.error instanceof ApiError && q.error.notFound;
    return (
      <Section>
        {missing ? (
          <Empty
            page
            title={m.missing}
            hint={m.missingHint}
            action={<Link to={to.txs()} className="button">{m.seeAll}</Link>}
          />
        ) : (
          <Failed page title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />
        )}
      </Section>
    );
  }
  const t = q.data;
  if (!t) return <Loading />;
  const confirmed = t.status === "confirmed";

  return (
    <>
      <PageTitle
        title={m.title(txTypeLabel(t.type))}
        sub={confirmed && t.time_ms > 0 ? common.timeAndAgo(formatTime(t.time_ms), timeAgo(t.time_ms, now)) : undefined}
        aside={
          <div className="flex flex-wrap items-center gap-4">
            <SimulationBadge record={t} />
            <StatusPill tone={confirmed ? "ok" : "warn"}>{confirmed ? m.confirmed : m.pending}</StatusPill>
          </div>
        }
      />
      <Section>
        <Fields>
          <Field label={m.id}>
            <HashText value={t.txid} full />
          </Field>
          <Field label={m.type}>
            <TxTypeTag type={t.type} />
          </Field>
          <Field label={m.sender}>
            <AddressTag address={t.sender} href={to.address(t.sender)} copy />
          </Field>
          <Payload t={t} />
          <Field label={m.fee} hint={m.feeHint}>
            <span className="num">{formatAmount(t.fee)} RWC</span>
            <span className="num ml-2 text-fg-3">{common.minUnit(Number(t.fee))}</span>
          </Field>
          <Field label="Nonce" hint={m.nonceHint}>
            <span className="num">{t.nonce}</span>
          </Field>
          {confirmed && t.height !== undefined && (
            <Field label={m.block}>
              <Link to={to.block(t.height)} className="link num">
                {formatInt(t.height)}
              </Link>
              {t.block_tx_count !== undefined && <span className="ml-2 text-fg-2">{m.position(t.index + 1, t.block_tx_count)}</span>}
            </Field>
          )}
        </Fields>
      </Section>

      <SigBytes t={t} />
      {confirmed && <Inclusion t={t} />}
      <RawBytes id={t.txid} tone={confirmed ? "band" : "ink"} />
    </>
  );
}

/** 这笔交易的字节：总数在左，构成按比例铺在底边。 */
function SigBytes({ t }: { t: TxDetail }) {
  const { home, tx: m } = useM();
  const sigs = t.sig_algs.map((alg) => ({ alg, bytes: sigAlg(alg).sigBytes }));
  const sigBytes = sigs.reduce((n, s) => n + s.bytes, 0);
  const body = Math.max(0, t.size - sigBytes);
  const parts = [
    { label: home.body, bytes: body, note: formatBytes(body) },
    ...sigs.map((s) => ({
      alg: s.alg,
      label: home.sigOf(sigAlg(s.alg).short),
      bytes: s.bytes,
      note: (
        <>
          {formatBytes(s.bytes)} <span className="ml-1 font-normal text-fg-2">{sigAlgRole(s.alg)}</span>
        </>
      ),
    })),
  ];
  return (
    <Section tone="band" title={m.sigs} flush>
      <div className="flex flex-wrap items-baseline gap-x-6 gap-y-1">
        <p className="num heading t-1">{formatBytes(t.size)}</p>
        <p className="text-fg-2">{m.split(formatBytes(sigBytes), formatBytes(body))}</p>
      </div>
      <BytesBar parts={parts} label={parts.map((p) => `${p.label} ${formatBytes(p.bytes)}`).join(", ")} />
    </Section>
  );
}

function Payload({ t }: { t: TxDetail }) {
  const { common, tx: m } = useM();
  switch (t.type) {
    case "PAY":
      return (
        <>
          <Field label={m.payee}>
            <AddressTag address={t.payload.to} href={to.address(t.payload.to)} copy />
          </Field>
          <Field label={m.amount}>
            <span className="num heading t-3">{formatAmount(t.payload.amount)} RWC</span>
          </Field>
        </>
      );
    case "ISSUE":
      return (
        <>
          <Field label={m.asset}>
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label={m.firstHolder}>
            <AddressTag address={t.payload.holder} href={to.address(t.payload.holder)} copy />
          </Field>
          <Field label={common.retention}>
            <span className="num">{common.days(t.payload.retention_days)}</span>
            <span className="mx-2 text-fg-3">{common.about(retentionLabel(t.payload.retention_days))}</span>
            <TierBadge tier={t.payload.tier} />
          </Field>
          <Field label={common.commitment} hint={m.commitmentHint}>
            <HashText value={t.payload.commitment} full />
          </Field>
        </>
      );
    case "TRANSFER":
      return (
        <>
          <Field label={m.asset}>
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label={m.transferee}>
            <AddressTag address={t.payload.to} href={to.address(t.payload.to)} copy />
          </Field>
          <Field label={m.onVersion} hint={m.onVersionHint}>
            <span className="num">{t.payload.expected_version}</span>
          </Field>
        </>
      );
    case "REDEEM":
      return (
        <>
          <Field label={m.asset}>
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label={m.onVersion}>
            <span className="num">{t.payload.expected_version}</span>
          </Field>
        </>
      );
    case "REGISTER":
      return (
        <Field label={m.registeredKeys}>
          <ul className="grid gap-1">
            <li>
              ML-DSA-44 <span className="num text-fg-2">{common.bytes(t.payload.mldsa44.length / 2)}</span>
            </li>
            <li>
              SLH-DSA-SHA2-128s <span className="num text-fg-2">{common.bytes(t.payload.slhdsa_sha2_128s.length / 2)}</span>
            </li>
            <li>
              ML-KEM-768 <span className="num text-fg-2">{common.bytes(t.payload.mlkem768.length / 2)}</span>
            </li>
          </ul>
        </Field>
      );
  }
}

function Inclusion({ t }: { t: TxDetail }) {
  const m = useM().tx;
  const proof = t.inclusion_proof ?? [];
  return (
    <Section title={m.proof} aside={m.siblings(proof.length)}>
      <p className="lede">
        {proof.length === 0 ? m.proofSingle : m.proofText}
      </p>
      {proof.length > 0 && (
        <ol className="mt-5 grid gap-1.5">
          {proof.map((h, i) => (
            <li key={h} className="flex items-baseline gap-3">
              <span className="num w-5 shrink-0 text-right text-fg-2">{i + 1}</span>
              <HashText value={h} head={32} tail={16} />
            </li>
          ))}
        </ol>
      )}
    </Section>
  );
}

function RawBytes({ id, tone }: { id: string; tone: "ink" | "band" }) {
  const m = useM().tx;
  const api = useApi();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ["tx", id, "raw"], queryFn: () => api.tx(id, true), enabled: open });
  return (
    <Section
      tone={tone}
      title={m.raw}
      aside={
        <button type="button" onClick={() => setOpen((v) => !v)} className="link" aria-expanded={open}>
          {open ? m.hide : m.show}
        </button>
      }
    >
      {!open ? (
        <p className="lede">{m.rawText}</p>
      ) : q.data?.raw ? (
        <pre className="max-h-80 overflow-auto rounded-control bg-sunken p-5 font-mono text-sm leading-relaxed break-all whitespace-pre-wrap text-fg-2">
          {q.data.raw}
        </pre>
      ) : q.isError ? (
        <p className="text-bad">{m.rawError(apiErrorText(q.error))}</p>
      ) : q.data ? (
        <p className="text-fg-2">{m.rawNone}</p>
      ) : (
        <Skeleton className="h-24 w-full" />
      )}
    </Section>
  );
}
