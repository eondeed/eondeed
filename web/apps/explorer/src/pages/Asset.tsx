import {
  ApiError,
  apiErrorText,
  formatInt,
  formatTime,
  retentionLabel,
  statusLabel,
  timeAgo,
} from "@eondeed/sdk";
import {
  AddressTag,
  EmptyState,
  ErrorState,
  Field,
  Fields,
  HashText,
  Panel,
  RouteLine,
  SigAlgList,
  Skeleton,
  StatusPill,
  TierBadge,
} from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useApi, useNow } from "../api";
import { useM } from "../i18n";
import { to } from "../routes";
import { PageTitle } from "../shell";
import { isSimulated, SimulationBadge, SimulationSummary } from "../simulation";

export function AssetPage() {
  const { common, asset: m, simulation } = useM();
  const { id = "" } = useParams();
  const [params, setParams] = useSearchParams();
  const at = params.get("height");
  const height = at && /^\d+$/.test(at) ? Number(at) : undefined;
  const api = useApi();
  const now = useNow();
  const q = useQuery({ queryKey: ["asset", id, height ?? "head"], queryFn: () => api.asset(id, height) });

  if (q.isError) {
    const missing = q.error instanceof ApiError && q.error.notFound;
    return (
      <Panel>
        {missing ? (
          <EmptyState
            title={height !== undefined ? m.notYet(height) : m.missing}
            hint={height !== undefined ? m.notYetHint : m.missingHint}
            action={
              height !== undefined ? (
                <button type="button" className="link" onClick={() => setParams({}, { replace: true })}>
                  {m.toLatest}
                </button>
              ) : (
                <Link to={to.assets()} className="link">{m.seeAll}</Link>
              )
            }
          />
        ) : (
          <ErrorState title={m.loadError} detail={apiErrorText(q.error)} onRetry={() => void q.refetch()} />
        )}
      </Panel>
    );
  }
  const a = q.data;
  if (!a) return <Skeleton className="h-96 w-full rounded-panel" />;
  const simulatedSteps = a.indexed ? a.steps.filter(isSimulated).length : 0;

  return (
    <>
      <PageTitle
        title={m.title}
        sub={
          a.indexed
            ? m.subIssued(formatTime(a.issued_time_ms), retentionLabel(a.retention_days))
            : m.sub(retentionLabel(a.retention_days))
        }
        aside={
          <div className="flex flex-wrap items-center gap-3">
            <SimulationBadge record={a} />
            <TierBadge tier={a.tier} />
            <StatusPill tone={a.status === "active" ? "ok" : "off"}>{statusLabel(a.status)}</StatusPill>
          </div>
        }
      />
      <div className="grid gap-5">
        {height !== undefined && (
          <p role="status" className="rounded-control border border-warn/35 bg-warn/10 px-4 py-2.5 text-sm">
            {m.asOf(<span className="num">{formatInt(a.height)}</span>)}
            <button type="button" className="link ml-2" onClick={() => setParams({}, { replace: true })}>
              {m.toLatest}
            </button>
          </p>
        )}

        <Panel
          title={m.route}
          aside={a.indexed && (
            <span>
              {m.steps(a.steps.length)}
              {simulatedSteps > 0 && <span className="text-warn"> · {simulation.steps(simulatedSteps)}</span>}
            </span>
          )}
        >
          {a.indexed ? (
            <RouteLine
              issuer={a.issuer}
              steps={a.steps}
              status={a.steps[a.steps.length - 1]?.type === "REDEEM" ? "redeemed" : "active"}
              now={now}
              addressHref={to.address}
              txHref={to.tx}
            />
          ) : (
            <p className="text-sm text-fg-2">{m.notIndexed}</p>
          )}
        </Panel>

        <SimulationSummary asset={a} />

        <Panel
          title={m.record}
          aside={m.readAt(<span className="num text-fg">{formatInt(a.height)}</span>)}
          flush
        >
          <Fields>
            <Field label={m.id} hint={m.idHint}>
              <HashText value={a.id} full />
            </Field>
            <Field label={common.issuer}>
              <AddressTag address={a.issuer} href={to.address(a.issuer)} copy />
            </Field>
            <Field label={a.status === "redeemed" ? m.lastHolder : common.holder}>
              <AddressTag address={a.holder} href={to.address(a.holder)} copy />
            </Field>
            <Field label={common.retention}>
              <span className="num">{common.days(a.retention_days)}</span>
              <span className="ml-2 text-fg-3">{common.about(retentionLabel(a.retention_days))}</span>
            </Field>
            <Field label={m.requiredSigs} hint={m.requiredSigsHint}>
              <SigAlgList algs={a.required_sigs} />
            </Field>
            <Field label={m.version} hint={m.versionHint}>
              <span className="num">{a.version}</span>
              {a.indexed && height === undefined && (
                <span className="ml-2 text-fg-3">{m.changed(timeAgo(a.updated_time_ms, now))}</span>
              )}
            </Field>
            <Field label={common.commitment} hint={m.commitmentHint}>
              <HashText value={a.commitment} full />
            </Field>
          </Fields>
        </Panel>

        <div className="grid gap-5 lg:grid-cols-2">
          <TimeTravel key={at ?? "head"} current={height} onGo={(h) => setParams(h ? { height: String(h) } : {}, { replace: true })} />
          <StateProofPanel id={a.id} height={height} />
        </div>
      </div>
    </>
  );
}

function TimeTravel({ current, onGo }: { current?: number; onGo: (h?: number) => void }) {
  const m = useM().asset;
  const [value, setValue] = useState(current?.toString() ?? "");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const v = value.trim();
    onGo(/^\d+$/.test(v) ? Number(v) : undefined);
  };
  return (
    <Panel title={m.travel}>
      <p className="max-w-[60ch] text-sm text-fg-2">
        {m.travelText}
      </p>
      <form onSubmit={submit} className="mt-3 flex gap-2">
        <input
          value={value}
          onChange={(e) => setValue(e.target.value)}
          inputMode="numeric"
          aria-label={m.blockHeight}
          placeholder={m.blockHeight}
          className="num h-9 w-36 rounded-control border border-line bg-sunken px-3 text-sm placeholder:text-fg-3 hover:border-line-strong"
        />
        <button type="submit" className="h-9 rounded-control border border-line-strong px-3.5 text-sm hover:bg-line">
          {m.go}
        </button>
      </form>
    </Panel>
  );
}

function StateProofPanel({ id, height }: { id: string; height?: number }) {
  const { common, asset: m } = useM();
  const api = useApi();
  const [asked, setAsked] = useState(false);
  const q = useQuery({
    queryKey: ["asset-proof", id, height ?? "head"],
    queryFn: () => api.assetProof(id, height),
    enabled: asked,
    staleTime: Infinity,
  });
  return (
    <Panel title={m.proof}>
      <p className="max-w-[60ch] text-sm text-fg-2">
        {m.proofText}
      </p>
      {!asked ? (
        <button
          type="button"
          onClick={() => setAsked(true)}
          className="mt-3 h-9 rounded-control border border-line-strong px-3.5 text-sm hover:bg-line"
        >
          {m.getProof}
        </button>
      ) : q.isError ? (
        <p className="mt-3 text-sm text-bad">{m.proofError(apiErrorText(q.error))}</p>
      ) : !q.data ? (
        <Skeleton className="mt-3 h-16 w-full" />
      ) : (
        <dl className="mt-3 grid gap-2 text-sm">
          <div className="flex items-center gap-3">
            <dt className="w-20 shrink-0 text-fg-2">{m.check}</dt>
            <dd>
              {q.data.verified ? (
                <StatusPill tone="ok">{m.checkOk}</StatusPill>
              ) : (
                <StatusPill tone="bad">{m.checkBad}</StatusPill>
              )}
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-20 shrink-0 text-fg-2">{common.height}</dt>
            <dd>
              <Link to={to.block(q.data.proof.height)} className="link num">
                {formatInt(q.data.proof.height)}
              </Link>
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-20 shrink-0 text-fg-2">{m.stateRoot}</dt>
            <dd className="min-w-0">
              <HashText value={q.data.proof.state_root} head={20} tail={12} />
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-20 shrink-0 text-fg-2">{m.entry}</dt>
            <dd className="num">{q.data.exists ? common.bytes(q.data.proof.value.length / 2) : m.absent}</dd>
          </div>
        </dl>
      )}
    </Panel>
  );
}
