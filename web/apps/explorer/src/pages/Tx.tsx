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
import {
  AddressTag,
  EmptyState,
  ErrorState,
  Field,
  Fields,
  HashText,
  Panel,
  SigAlgChip,
  SizeBar,
  Skeleton,
  StatusPill,
  TierBadge,
  TxTypeTag,
} from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { useApi, useNow } from "../api";
import { useM } from "../i18n";
import { to } from "../routes";
import { PageTitle } from "../shell";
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
      <Panel>
        {missing ? (
          <EmptyState
            title={m.missing}
            hint={m.missingHint}
            action={<Link to={to.txs()} className="link">{m.seeAll}</Link>}
          />
        ) : (
          <ErrorState title={m.loadError} detail={apiErrorText(q.error)} onRetry={() => void q.refetch()} />
        )}
      </Panel>
    );
  }
  const t = q.data;
  if (!t) return <Skeleton className="h-96 w-full rounded-panel" />;
  const confirmed = t.status === "confirmed";
  const sigBytes = t.sig_algs.reduce((n, a) => n + sigAlg(a).sigBytes, 0);

  return (
    <>
      <PageTitle
        title={m.title(txTypeLabel(t.type))}
        sub={confirmed && t.time_ms > 0 ? common.timeAndAgo(formatTime(t.time_ms), timeAgo(t.time_ms, now)) : undefined}
        aside={
          <div className="flex flex-wrap items-center gap-3">
            <SimulationBadge record={t} />
            <StatusPill tone={confirmed ? "ok" : "warn"}>{confirmed ? m.confirmed : m.pending}</StatusPill>
          </div>
        }
      />
      <div className="grid gap-5">
        <Panel flush>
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
        </Panel>

        <Panel title={m.sigs}>
          <div className="grid gap-5 md:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)] md:items-center">
            <ul className="grid gap-2">
              {t.sig_algs.map((a) => (
                <li key={a} className="flex items-baseline justify-between gap-4">
                  <SigAlgChip alg={a} />
                  <span className="text-sm text-fg-2">{sigAlgRole(a)}</span>
                </li>
              ))}
            </ul>
            <div>
              <p className="num text-xl font-medium">{formatBytes(t.size)}</p>
              <SizeBar size={t.size} sigAlgs={t.sig_algs} className="mt-2 h-2.5" />
              <p className="mt-2 text-sm text-fg-2">
                {m.split(formatBytes(sigBytes), formatBytes(Math.max(0, t.size - sigBytes)))}
              </p>
            </div>
          </div>
        </Panel>

        {confirmed && <Inclusion t={t} />}
        <RawBytes id={t.txid} />
      </div>
    </>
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
            <span className="num text-lg font-medium">{formatAmount(t.payload.amount)} RWC</span>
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
          <ul className="grid gap-1 text-sm">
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
    <Panel title={m.proof} aside={m.siblings(proof.length)}>
      <p className="max-w-[68ch] text-sm text-fg-2">
        {proof.length === 0 ? m.proofSingle : m.proofText}
      </p>
      {proof.length > 0 && (
        <ol className="mt-3 grid gap-1.5">
          {proof.map((h, i) => (
            <li key={h} className="flex items-baseline gap-3">
              <span className="num w-5 shrink-0 text-right text-sm text-fg-3">{i + 1}</span>
              <HashText value={h} head={32} tail={16} />
            </li>
          ))}
        </ol>
      )}
    </Panel>
  );
}

function RawBytes({ id }: { id: string }) {
  const m = useM().tx;
  const api = useApi();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ["tx", id, "raw"], queryFn: () => api.tx(id, true), enabled: open });
  return (
    <Panel
      title={m.raw}
      aside={
        <button type="button" onClick={() => setOpen((v) => !v)} className="link" aria-expanded={open}>
          {open ? m.hide : m.show}
        </button>
      }
    >
      {!open ? (
        <p className="text-sm text-fg-2">{m.rawText}</p>
      ) : q.data?.raw ? (
        <pre className="max-h-72 overflow-auto rounded-control bg-sunken p-3 font-mono text-xs leading-relaxed break-all whitespace-pre-wrap text-fg-2">
          {q.data.raw}
        </pre>
      ) : q.isError ? (
        <p className="text-sm text-bad">{m.rawError(apiErrorText(q.error))}</p>
      ) : q.data ? (
        <p className="text-sm text-fg-2">{m.rawNone}</p>
      ) : (
        <Skeleton className="h-24 w-full" />
      )}
    </Panel>
  );
}
