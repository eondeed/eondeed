import {
  ApiError,
  formatInt,
  formatTime,
  retentionLabel,
  STATUS_LABEL,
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
import { to } from "../routes";
import { PageTitle } from "../shell";

export function AssetPage() {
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
            title={height !== undefined ? `高度 ${formatInt(height)} 时还没有这张仓单` : "没有这张仓单"}
            hint={height !== undefined ? "它是在更晚的区块里签发的。" : "这个 ID 不是仓单的资产 ID。"}
            action={
              height !== undefined ? (
                <button type="button" className="link" onClick={() => setParams({}, { replace: true })}>
                  回到最新状态
                </button>
              ) : (
                <Link to={to.assets()} className="link">查看全部仓单</Link>
              )
            }
          />
        ) : (
          <ErrorState title="仓单没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
        )}
      </Panel>
    );
  }
  const a = q.data;
  if (!a) return <Skeleton className="h-96 w-full rounded-panel" />;

  return (
    <>
      <PageTitle
        title="仓单"
        sub={
          a.indexed
            ? `${formatTime(a.issued_time_ms)} 签发，存证 ${retentionLabel(a.retention_days)}`
            : `存证 ${retentionLabel(a.retention_days)}`
        }
        aside={
          <div className="flex items-center gap-3">
            <TierBadge tier={a.tier} />
            <StatusPill tone={a.status === "active" ? "ok" : "off"}>{STATUS_LABEL[a.status]}</StatusPill>
          </div>
        }
      />
      <div className="grid gap-5">
        {height !== undefined && (
          <p role="status" className="rounded-control border border-warn/35 bg-warn/10 px-4 py-2.5 text-sm">
            下面的链上记录是高度 <span className="num">{formatInt(a.height)}</span> 时的样子，不是最新状态。
            <button type="button" className="link ml-2" onClick={() => setParams({}, { replace: true })}>
              回到最新状态
            </button>
          </p>
        )}

        <Panel title="流转路线" aside={a.indexed ? `${a.steps.length} 步` : undefined}>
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
            <p className="text-sm text-fg-2">索引还没有同步到这张仓单，流转路线稍后出现。</p>
          )}
        </Panel>

        <Panel
          title="链上记录"
          aside={
            <>
              读取高度 <span className="num text-fg">{formatInt(a.height)}</span>
            </>
          }
          flush
        >
          <Fields>
            <Field label="资产 ID" hint="由链 ID、发行人和发行人的 Nonce 算出">
              <HashText value={a.id} full />
            </Field>
            <Field label="发行人">
              <AddressTag address={a.issuer} href={to.address(a.issuer)} copy />
            </Field>
            <Field label={a.status === "redeemed" ? "核销时的持有人" : "持有人"}>
              <AddressTag address={a.holder} href={to.address(a.holder)} copy />
            </Field>
            <Field label="存证期限">
              <span className="num">{formatInt(a.retention_days)} 天</span>
              <span className="ml-2 text-fg-3">约 {retentionLabel(a.retention_days)}</span>
            </Field>
            <Field label="要求的签名" hint="转让和核销必须正好带这些签名，多一个少一个都会被拒绝">
              <SigAlgList algs={a.required_sigs} />
            </Field>
            <Field label="版本" hint="每转让或核销一次加一">
              <span className="num">{a.version}</span>
              {a.indexed && height === undefined && (
                <span className="ml-2 text-fg-3">最近变动于 {timeAgo(a.updated_time_ms, now)}</span>
              )}
            </Field>
            <Field label="资料承诺" hint="链下资料的哈希承诺。资料本身不上链，授权的审计方可以凭它核对">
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
  const [value, setValue] = useState(current?.toString() ?? "");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const v = value.trim();
    onGo(/^\d+$/.test(v) ? Number(v) : undefined);
  };
  return (
    <Panel title="按高度回看">
      <p className="max-w-[60ch] text-sm text-fg-2">
        状态树保留了每个高度的记录。输入一个高度，看这张仓单当时在谁手里、是什么版本。
      </p>
      <form onSubmit={submit} className="mt-3 flex gap-2">
        <input
          value={value}
          onChange={(e) => setValue(e.target.value)}
          inputMode="numeric"
          aria-label="区块高度"
          placeholder="区块高度"
          className="num h-9 w-36 rounded-control border border-line bg-sunken px-3 text-sm placeholder:text-fg-3 hover:border-line-strong"
        />
        <button type="submit" className="h-9 rounded-control border border-line-strong px-3.5 text-sm hover:bg-line">
          查看
        </button>
      </form>
    </Panel>
  );
}

function StateProofPanel({ id, height }: { id: string; height?: number }) {
  const api = useApi();
  const [asked, setAsked] = useState(false);
  const q = useQuery({
    queryKey: ["asset-proof", id, height ?? "head"],
    queryFn: () => api.assetProof(id, height),
    enabled: asked,
    staleTime: Infinity,
  });
  return (
    <Panel title="状态证明">
      <p className="max-w-[60ch] text-sm text-fg-2">
        一段默克尔路径，把这条仓单记录连到某个高度的状态根。拿到它的人不必信任节点，对照区块头就能确认记录是真的。
      </p>
      {!asked ? (
        <button
          type="button"
          onClick={() => setAsked(true)}
          className="mt-3 h-9 rounded-control border border-line-strong px-3.5 text-sm hover:bg-line"
        >
          取状态证明
        </button>
      ) : q.isError ? (
        <p className="mt-3 text-sm text-bad">证明没有取到：{q.error.message}</p>
      ) : !q.data ? (
        <Skeleton className="mt-3 h-16 w-full" />
      ) : (
        <dl className="mt-3 grid gap-2 text-sm">
          <div className="flex items-center gap-3">
            <dt className="w-16 shrink-0 text-fg-2">校验</dt>
            <dd>
              {q.data.verified ? (
                <StatusPill tone="ok">后端已验证，路径能连到状态根</StatusPill>
              ) : (
                <StatusPill tone="bad">路径连不到状态根</StatusPill>
              )}
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-16 shrink-0 text-fg-2">高度</dt>
            <dd>
              <Link to={to.block(q.data.proof.height)} className="link num">
                {formatInt(q.data.proof.height)}
              </Link>
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-16 shrink-0 text-fg-2">状态根</dt>
            <dd className="min-w-0">
              <HashText value={q.data.proof.state_root} head={20} tail={12} />
            </dd>
          </div>
          <div className="flex items-baseline gap-3">
            <dt className="w-16 shrink-0 text-fg-2">记录</dt>
            <dd className="num">{q.data.exists ? `${formatInt(q.data.proof.value.length / 2)} 字节` : "这个高度上不存在"}</dd>
          </div>
        </dl>
      )}
    </Panel>
  );
}
