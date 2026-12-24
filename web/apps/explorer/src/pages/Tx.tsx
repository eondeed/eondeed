import {
  ApiError,
  formatAmount,
  formatBytes,
  formatInt,
  formatTime,
  retentionLabel,
  sigAlg,
  timeAgo,
  TX_TYPE_LABEL,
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
import { to } from "../routes";
import { PageTitle } from "../shell";

export function TxPage() {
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
            title="没有这笔交易"
            hint="它可能被节点拒绝了，也可能这个 ID 不是交易 ID。"
            action={<Link to={to.txs()} className="link">查看全部交易</Link>}
          />
        ) : (
          <ErrorState title="交易没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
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
        title={`${TX_TYPE_LABEL[t.type] ?? t.type}交易`}
        sub={confirmed && t.time_ms > 0 ? `${formatTime(t.time_ms)}，${timeAgo(t.time_ms, now)}` : undefined}
        aside={
          confirmed ? (
            <StatusPill tone="ok">已确认</StatusPill>
          ) : (
            <StatusPill tone="warn">在交易池中，等待打包</StatusPill>
          )
        }
      />
      <div className="grid gap-5">
        <Panel flush>
          <Fields>
            <Field label="交易 ID">
              <HashText value={t.txid} full />
            </Field>
            <Field label="类型">
              <TxTypeTag type={t.type} />
            </Field>
            <Field label="发送者">
              <AddressTag address={t.sender} href={to.address(t.sender)} copy />
            </Field>
            <Payload t={t} />
            <Field label="手续费" hint="固定部分加交易的字节数">
              <span className="num">{formatAmount(t.fee)} RWC</span>
              <span className="num ml-2 text-fg-3">{formatInt(Number(t.fee))} 最小单位</span>
            </Field>
            <Field label="Nonce" hint="发送者的第几笔交易，从 0 起">
              <span className="num">{t.nonce}</span>
            </Field>
            {confirmed && t.height !== undefined && (
              <Field label="所在区块">
                <Link to={to.block(t.height)} className="link num">
                  {formatInt(t.height)}
                </Link>
                <span className="ml-2 text-fg-2">
                  第 <span className="num">{t.index + 1}</span> 笔，该块共 <span className="num">{t.block_tx_count}</span> 笔
                </span>
              </Field>
            )}
          </Fields>
        </Panel>

        <Panel title="签名与字节">
          <div className="grid gap-5 md:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)] md:items-center">
            <ul className="grid gap-2">
              {t.sig_algs.map((a) => (
                <li key={a} className="flex items-baseline justify-between gap-4">
                  <SigAlgChip alg={a} />
                  <span className="text-sm text-fg-2">{sigAlg(a).role}</span>
                </li>
              ))}
            </ul>
            <div>
              <p className="num text-xl font-medium">{formatBytes(t.size)}</p>
              <SizeBar size={t.size} sigAlgs={t.sig_algs} className="mt-2 h-2.5" />
              <p className="mt-2 text-sm text-fg-2">
                签名占 <span className="num text-fg">{formatBytes(sigBytes)}</span>，正文占{" "}
                <span className="num text-fg">{formatBytes(Math.max(0, t.size - sigBytes))}</span>。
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
  switch (t.type) {
    case "PAY":
      return (
        <>
          <Field label="收款方">
            <AddressTag address={t.payload.to} href={to.address(t.payload.to)} copy />
          </Field>
          <Field label="金额">
            <span className="num text-lg font-medium">{formatAmount(t.payload.amount)} RWC</span>
          </Field>
        </>
      );
    case "ISSUE":
      return (
        <>
          <Field label="仓单">
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label="初始持有人">
            <AddressTag address={t.payload.holder} href={to.address(t.payload.holder)} copy />
          </Field>
          <Field label="存证期限">
            <span className="num">{formatInt(t.payload.retention_days)} 天</span>
            <span className="mx-2 text-fg-3">约 {retentionLabel(t.payload.retention_days)}</span>
            <TierBadge tier={t.payload.tier} />
          </Field>
          <Field label="资料承诺" hint="链下资料的哈希承诺。资料本身不上链">
            <HashText value={t.payload.commitment} full />
          </Field>
        </>
      );
    case "TRANSFER":
      return (
        <>
          <Field label="仓单">
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label="受让人">
            <AddressTag address={t.payload.to} href={to.address(t.payload.to)} copy />
          </Field>
          <Field label="作用的版本" hint="签名时看到的仓单版本。版本对不上的转让会被拒绝">
            <span className="num">{t.payload.expected_version}</span>
          </Field>
        </>
      );
    case "REDEEM":
      return (
        <>
          <Field label="仓单">
            <HashText value={t.payload.asset_id} href={to.asset(t.payload.asset_id)} head={24} tail={12} />
          </Field>
          <Field label="作用的版本">
            <span className="num">{t.payload.expected_version}</span>
          </Field>
        </>
      );
    case "REGISTER":
      return (
        <Field label="登记的公钥">
          <ul className="grid gap-1 text-sm">
            <li>
              ML-DSA-44 <span className="num text-fg-2">{formatInt(t.payload.mldsa44.length / 2)} 字节</span>
            </li>
            <li>
              SLH-DSA-SHA2-128s <span className="num text-fg-2">{formatInt(t.payload.slhdsa_sha2_128s.length / 2)} 字节</span>
            </li>
            <li>
              ML-KEM-768 <span className="num text-fg-2">{formatInt(t.payload.mlkem768.length / 2)} 字节</span>
            </li>
          </ul>
        </Field>
      );
  }
}

function Inclusion({ t }: { t: TxDetail }) {
  const proof = t.inclusion_proof ?? [];
  return (
    <Panel title="包含证明" aside={`${proof.length} 个兄弟哈希`}>
      <p className="max-w-[68ch] text-sm text-fg-2">
        用这些哈希可以从这笔交易一路算到区块头里的交易根，证明它确实在这个区块里，不需要下载整块。
        {proof.length === 0 && "这个区块只有这一笔交易，它的哈希就是交易根，所以不需要兄弟哈希。"}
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
  const api = useApi();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ["tx", id, "raw"], queryFn: () => api.tx(id, true), enabled: open });
  return (
    <Panel
      title="原始字节"
      aside={
        <button type="button" onClick={() => setOpen((v) => !v)} className="link" aria-expanded={open}>
          {open ? "收起" : "显示"}
        </button>
      }
    >
      {!open ? (
        <p className="text-sm text-fg-2">交易的规范 CBOR 编码。节点的所有检查和签名都基于这份字节。</p>
      ) : q.data?.raw ? (
        <pre className="max-h-72 overflow-auto rounded-control bg-sunken p-3 font-mono text-xs leading-relaxed break-all whitespace-pre-wrap text-fg-2">
          {q.data.raw}
        </pre>
      ) : q.isError ? (
        <p className="text-sm text-bad">原始字节没有取到：{q.error.message}</p>
      ) : q.data ? (
        <p className="text-sm text-fg-2">后端没有返回原始字节。</p>
      ) : (
        <Skeleton className="h-24 w-full" />
      )}
    </Panel>
  );
}
