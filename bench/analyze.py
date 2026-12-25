#!/usr/bin/env python3
"""汇总一组实验运行的结果，出表和图。

用法:
    python3 bench/analyze.py <结果目录> [受干扰的界限]

第二个参数是判断一次运行受没受干扰的界限（共识验签平均每次的微秒数），默认
235，0 表示不判断。受干扰的运行在 tables.md 开头列出，不从汇总里剔除。

结果目录下每次运行一个子目录，里面有 rwabench run 写的 summary.json
（scripts/bench.sh 就是这样放的）。输出写在 <结果目录>/analysis/：

    runs.csv      每次运行一行
    summary.csv   按"网络条件、到达率、组别、长期仓单占比"分组，各指标的均值、标准差和轮数
    tables.md     论文用的表：各组的指标，以及 C 组相对 B 组的节省
    *.png *.pdf   图。文件名带到达率和网络条件，例如 latency-r60-none.png

图上每个点是同一配置各轮的均值，竖线是标准差。只有一轮时没有竖线。
图里的数都在 tables.md 和 summary.csv 里。

需要 pandas 和 matplotlib。
"""

import json
import math
import pathlib
import re
import sys

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
import pandas as pd  # noqa: E402
from matplotlib import font_manager  # noqa: E402

# ---------------------------------------------------------------------------
# 样式。三个组别的颜色在所有图里固定；文字一律用墨色，不用数据的颜色。
# 两组颜色都用色觉障碍模拟检查过（两两之间都分得开）。

INK = "#191919"
INK2 = "#666666"
GRID = "#e7e7e7"
GROUP_COLOR = {"A": "#257de0", "B": "#f47230", "C": "#00b894"}
GROUP_NAME = {"A": "A 组：全部单签", "B": "B 组：全部双签", "C": "C 组：按期限分级"}
TIER_COLOR = {"single": "#6a4ce2", "dual": "#f2a600"}
TIER_NAME = {"single": "单签交易", "dual": "双签交易"}

SIG_SINGLE = 2420  # ML-DSA-44
SIG_SLH = 7856  # SLH-DSA-SHA2-128s


def setup_fonts():
    have = {f.name for f in font_manager.fontManager.ttflist}
    wanted = ["PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Source Han Sans SC",
              "Microsoft YaHei", "SimHei", "Arial Unicode MS", "PingFang HK"]
    found = [n for n in wanted if n in have]
    if not found:
        print("警告：没有找到中文字体，图上的中文会显示成方框", file=sys.stderr)
    plt.rcParams.update({
        "font.sans-serif": found + ["DejaVu Sans"],
        "font.family": "sans-serif",
        "axes.unicode_minus": False,
        "font.size": 10,
        "pdf.fonttype": 42,
        "text.color": INK,
        "axes.labelcolor": INK2,
        "xtick.color": INK2,
        "ytick.color": INK2,
        "axes.edgecolor": GRID,
        "figure.facecolor": "white",
        "axes.facecolor": "white",
    })


def style_axes(ax, title, ylabel):
    ax.set_title(title, loc="left", fontsize=11, color=INK, pad=10)
    ax.set_ylabel(ylabel)
    ax.grid(axis="y", color=GRID, linewidth=1, linestyle="-")
    ax.set_axisbelow(True)
    for side in ("top", "right"):
        ax.spines[side].set_visible(False)
    for side in ("left", "bottom"):
        ax.spines[side].set_color(GRID)
    ax.tick_params(length=0)
    ax.yaxis.set_major_formatter(matplotlib.ticker.FuncFormatter(lambda v, _: fmt(v)))


def fmt(v, digits=None):
    """整数带千分位；小数按大小留位数。"""
    if v is None or (isinstance(v, float) and math.isnan(v)):
        return "—"
    if digits is None:
        a = abs(v)
        digits = 0 if a >= 100 or float(v).is_integer() else (1 if a >= 10 else 2)
    return f"{v:,.{digits}f}"


# ---------------------------------------------------------------------------
# 读入。

METRICS = {
    "confirmed_tps": "确认吞吐（笔每秒）",
    "sent_tps": "发送速率（笔每秒）",
    "latency_p50": "确认时间 P50（毫秒）",
    "latency_p95": "确认时间 P95（毫秒）",
    "latency_single_p50": "单签交易 P50（毫秒）",
    "latency_single_p95": "单签交易 P95（毫秒）",
    "latency_dual_p50": "双签交易 P50（毫秒）",
    "latency_dual_p95": "双签交易 P95（毫秒）",
    "avg_sig_bytes": "平均签名字节数",
    "avg_tx_bytes": "平均交易字节数",
    "ledger_bytes_per_tx": "每笔交易的账本字节数",
    "commit_share": "提交证书占账本的比例",
    "avg_block_bytes": "平均区块字节数",
    "avg_block_fill": "区块装满程度",
    "p2p_out_bytes_per_tx": "每笔交易的节点间流量（字节）",
    "p2p_out_mbps_mean": "每个节点发出的流量（Mbit/s）",
    "cpu_cores_mean": "每个节点占用的 CPU 核数",
    "cpu_ms_per_tx": "每笔交易的 CPU 时间（毫秒，全部节点）",
    "tx_verify_ms_per_tx": "每笔交易的验签时间（毫秒，全部节点）",
    "tx_verify_cpu_share": "交易验签耗时与节点 CPU 时间之比",
    "disk_growth_bytes_mean": "每个节点的磁盘增长（字节）",
    "sync_write_ms_mean": "每次同步写入的耗时（毫秒）",
    "sync_write_ms_max": "节点启动以来最久的一次同步写入（毫秒）",
    "db_stalls": "数据库暂停写入的次数",
    "avg_fee": "平均手续费",
    "reject_rate": "拒绝率",
    "timeout_rate": "超时率",
    "starved_sends": "因没有空闲序列而推迟的发送次数",
    "blocks": "区块数",
    "blocks_after_round_0": "换过轮的区块数",
    "avg_block_interval_ms": "平均出块间隔（毫秒）",
    "max_mempool_txs": "交易池最多的笔数",
}


def to_float(text):
    try:
        return float(text)
    except (TypeError, ValueError):
        return float("nan")


def probe_us(summary):
    """窗口内共识投票（ML-DSA-65）平均每次验签用的微秒数。

    这种验签在所有配置下是同一种计算，耗时只随机器快慢变化，用来判断一次运行
    有没有被宿主机上别的程序拖慢。
    """
    for v in summary.get("verify") or []:
        if v["alg"] == "ML-DSA-65" and v["count"]:
            return v["total_ms"] / v["count"] * 1000
    return float("nan")


def load_runs(root):
    rows = []
    for path in sorted(root.glob("*/summary.json")):
        s = json.loads(path.read_text(encoding="utf-8"))
        labels = s.get("labels") or {}
        days = s["dual_sig_min_days"]
        row = {
            "run": path.parent.name,
            "group": labels.get("group") or {0: "A", 1: "B"}.get(days, "C"),
            "share": float(labels.get("share", round(s["long_share"] * 100, 3))),
            "rate": float(labels.get("rate", s["rate_target_tps"])),
            "netem": labels.get("netem", "none"),
            "round": int(labels.get("round", 1)),
            "commit": labels.get("commit", ""),
            "attempt": int(labels.get("attempt", 1)),
            "host_load": to_float(labels.get("host_load")),
            "host_idle": to_float(labels.get("host_idle")),
            "probe_us": probe_us(s),
            "lanes": s.get("lanes", float("nan")),
            "warmup_s": s.get("warmup_s", float("nan")),
            "nodes": s["nodes"],
            "duration_s": s["duration_s"],
            "sigcache_size": s["sigcache_size"],
            "workload_exhausted": s["workload_exhausted"],
            "dead_lanes": s["dead_lanes"],
            # 旧版压测工具的汇总里没有这一项。
            "lost_replies": s.get("lost_replies", 0),
            "sent": s["sent"],
            "confirmed_in_window": s["confirmed_in_window"],
        }
        for key in ("latency", "latency_single", "latency_dual"):
            for q in ("p50", "p95"):
                lat = s[key + "_ms"]
                row[f"{key}_{q}"] = lat[q] if lat["n"] else float("nan")
        for key in METRICS:
            if key not in row:
                row[key] = s.get(key, float("nan"))  # 旧版本的结果里没有后来加的指标
        rows.append(row)
    return pd.DataFrame(rows)


def aggregate(runs):
    keys = ["netem", "rate", "group", "share"]
    agg = runs.groupby(keys)[list(METRICS)].agg(["mean", "std"])
    agg.columns = [f"{m}_{stat}" for m, stat in agg.columns]
    agg.insert(0, "rounds", runs.groupby(keys).size())
    return agg.reset_index()


# ---------------------------------------------------------------------------
# 图。


def series_plot(ax, data, x, metric, entities, colors, names, scale=1.0):
    """每个实体一条线（只有一个横坐标值时画成细柱），返回画出的实体。"""
    xs = sorted(data[x].unique())
    drawn = []
    single = len(xs) == 1
    present = [e for e in entities if not data[data["_entity"] == e][f"{metric}_mean"].dropna().empty]
    peaks = []  # 每个实体的最高点，含误差线
    for k, entity in enumerate(present):
        d = data[data["_entity"] == entity].sort_values(x)
        d = d[d[f"{metric}_mean"].notna()]
        mean = d[f"{metric}_mean"] * scale
        std = (d[f"{metric}_std"] * scale).fillna(0)
        if single:
            pos = k - (len(present) - 1) / 2
            ax.bar(pos, mean.iloc[0], width=0.28, color=colors[entity], label=names[entity], zorder=3)
            if std.iloc[0] > 0:
                ax.errorbar(pos, mean.iloc[0], yerr=std.iloc[0], color=INK2, linewidth=1, zorder=4)
            ax.annotate(fmt(mean.iloc[0]), (pos, mean.iloc[0] + std.iloc[0]), xytext=(0, 4),
                        textcoords="offset points", ha="center", va="bottom", fontsize=9, color=INK)
        else:
            ax.errorbar(d[x], mean, yerr=std if (std > 0).any() else None, color=colors[entity], linewidth=2,
                        marker="o", markersize=8, markeredgecolor="white", markeredgewidth=2,
                        elinewidth=1, capsize=0, label=names[entity], zorder=3,
                        solid_capstyle="round", solid_joinstyle="round")
        drawn.append((entity, d[x].tolist(), mean.tolist()))
        peaks.append(float((mean + std).max()))
    if single:
        ax.set_xticks([k - (len(present) - 1) / 2 for k in range(len(present))])
        ax.set_xticklabels([names[e].split("：")[0] for e in present])
        ax.set_xlim(-len(present) / 2 - 0.3, len(present) / 2 + 0.3)
    else:
        ax.set_xticks(xs)
        ax.set_xticklabels([fmt(v) for v in xs])
    ax.set_ylim(bottom=0)
    # 纵轴上限要容得下误差线和它上面的数值标注，否则标注会顶到小图的标题。
    top = max(peaks, default=1)
    ax.set_ylim(top=top * 1.18 if top > 0 else 1)
    return drawn, single


def end_labels(ax, drawn):
    """线的末端各标一个数；末端挤在一起时不标，交给图例和表。"""
    ends = [(m[-1], xs[-1]) for _, xs, m in drawn if m]
    if len(ends) < 1:
        return
    lo, hi = ax.get_ylim()
    values = sorted(v for v, _ in ends)
    if any(b - a < (hi - lo) * 0.07 for a, b in zip(values, values[1:])):
        return
    for value, xpos in ends:
        ax.annotate(fmt(value), (xpos, value), xytext=(8, 0), textcoords="offset points",
                    ha="left", va="center", fontsize=9, color=INK)
    left, right = ax.get_xlim()
    ax.set_xlim(left, right + (right - left) * 0.10)


def reference_line(ax, y, text):
    """参考线：虚线，次要墨色，末端写上名字和数。"""
    ax.axhline(y, color=INK2, linewidth=1.5, linestyle=(0, (6, 4)), zorder=2)
    ax.annotate(text, (1, y), xycoords=("axes fraction", "data"), xytext=(-4, 4),
                textcoords="offset points", ha="right", va="bottom", fontsize=9, color=INK2)
    lo, hi = ax.get_ylim()
    if y * 1.12 > hi:
        ax.set_ylim(top=y * 1.18)


def header(fig, title, where, handles, labels):
    """图的抬头：第一行左边是图名、右边是图例，第二行是实验条件。条件再长也不会和图例撞上。"""
    fig.text(0.02, 0.975, title, fontsize=12, color=INK, ha="left", va="top")
    fig.text(0.02, 0.915, where, fontsize=9.5, color=INK2, ha="left", va="top")
    if handles and len(handles) > 1:
        fig.legend(handles, labels, loc="upper right", bbox_to_anchor=(0.99, 0.995), ncol=len(handles),
                   frameon=False, fontsize=9, labelcolor=INK2, handlelength=1.6, columnspacing=1.4)


def figure(panels, data, x, xlabel, entities, colors, names, path, title, where, note=None):
    """panels: [(指标, 标题, 纵轴名, 倍率, 画完后的回调)]。每个指标一个小图，各有各的纵轴。"""
    fig, axes = plt.subplots(1, len(panels), figsize=(4.6 * len(panels) + 0.6, 4.3), squeeze=False)
    handles = labels = None
    for ax, (metric, panel_title, ylabel, scale, extra) in zip(axes[0], panels):
        drawn, single = series_plot(ax, data, x, metric, entities, colors, names, scale)
        style_axes(ax, panel_title, ylabel)
        if not single:
            ax.set_xlabel(xlabel)
            end_labels(ax, drawn)
        if extra:
            extra(ax, single)
        if handles is None and drawn:
            handles, labels = ax.get_legend_handles_labels()
    header(fig, title, where, handles, labels)
    if note:
        fig.text(0.02, 0.012, note, fontsize=8.5, color=INK2, ha="left", va="bottom")
    fig.tight_layout(rect=(0, 0.04 if note else 0, 1, 0.87))
    fig.savefig(path.with_suffix(".png"), dpi=200)
    fig.savefig(path.with_suffix(".pdf"))
    plt.close(fig)
    return path.with_suffix(".png").name


def network_text(netem):
    """把结果目录里的网络标签（如 20mbit-50ms）写成人读的话。"""
    if netem == "none":
        return "不限速的网络"
    m = re.fullmatch(r"(\d+(?:\.\d+)?)([kmg])bit-(\d+(?:\.\d+)?)ms", netem)
    if not m:
        return f"节点间 {netem}"
    unit = {"k": "kbit/s", "m": "Mbit/s", "g": "Gbit/s"}[m.group(2)]
    return f"每个节点发往其他节点限速 {m.group(1)} {unit}、单向延迟 {m.group(3)} ms"


def condition_text(rate, netem):
    rate_text = "发送不限速（测饱和吞吐）" if rate == 0 else f"到达率 {fmt(rate)} 笔每秒"
    return f"{rate_text}，{network_text(netem)}"


def make_figures(agg, out):
    made = []
    groups = [g for g in "ABC" if g in set(agg["group"])]
    for (netem, rate), cond in agg.groupby(["netem", "rate"]):
        cond = cond.assign(_entity=cond["group"])
        tag = f"r{fmt(rate, 0).replace(',', '')}-{netem}"
        where = condition_text(rate, netem)
        rounds = int(cond["rounds"].min())
        note = f"每个值是 {rounds} 轮的均值" + ("，竖线是标准差。" if rounds > 1 else "。") + "数值见 tables.md。"
        xlabel = "长期仓单占比（%）"
        common = dict(data=cond, x="share", xlabel=xlabel, entities=groups, colors=GROUP_COLOR, names=GROUP_NAME, note=note)

        def formula(ax, single):
            # C 组的平均签名字节数应当落在这条算式上：2,420 + 7,856 × 占比。
            if "C" not in groups or single:
                return
            xs = sorted(cond["share"].unique())
            ax.plot(xs, [SIG_SINGLE + SIG_SLH * v / 100 for v in xs], color=INK2, linewidth=1.5,
                    linestyle=(0, (6, 4)), zorder=2)
            # 算式的线与 C 组的线几乎重合，说明写在线的中段下方。
            mid = (xs[0] + xs[-1]) / 2
            ax.annotate("虚线：2,420 + 7,856 × 占比", (mid, SIG_SINGLE + SIG_SLH * mid / 100), xytext=(10, -16),
                        textcoords="offset points", ha="left", va="top", fontsize=9, color=INK2)

        made.append(figure([
            ("avg_sig_bytes", "每笔交易的签名", "字节", 1, formula),
            ("ledger_bytes_per_tx", "每笔交易占的账本（含区块头和提交证书）", "字节", 1, None),
        ], path=out / f"bytes-{tag}", title="字节开销", where=where, **common))

        # 固定到达率下没跟上的配置圈出来：它们的确认时间是排队排出来的。
        over = cond[cond["sent_tps_mean"] < 0.95 * rate] if rate > 0 else cond.iloc[0:0]

        def ring(metric):
            def draw(ax, single):
                if single:
                    return
                for _, r in over.iterrows():
                    ax.plot([r["share"]], [r[f"{metric}_mean"]], marker="o", markersize=15, markerfacecolor="none",
                            markeredgecolor=INK2, markeredgewidth=1.2, linestyle="none", zorder=5)
            return draw

        latency_note = note
        if not over.empty:
            latency_note += f"圈出的点没有达到每秒 {fmt(rate)} 笔，确认时间反映的是排队。"
        made.append(figure([
            ("latency_p50", "确认时间 P50", "毫秒", 1, ring("latency_p50")),
            ("latency_p95", "确认时间 P95", "毫秒", 1, ring("latency_p95")),
        ], path=out / f"latency-{tag}", title="从提交到确认", where=where, **{**common, "note": latency_note}))

        def target(ax, single):
            if rate > 0:
                reference_line(ax, rate, f"到达率 {fmt(rate)}")

        made.append(figure([
            ("confirmed_tps", "确认吞吐", "笔每秒", 1, target),
            ("avg_block_fill", "区块装满程度", "%", 100, None),
        ], path=out / f"throughput-{tag}", title="吞吐", where=where, **common))

        made.append(figure([
            ("p2p_out_bytes_per_tx", "每笔交易的节点间流量", "字节（全部节点发出）", 1, None),
            ("tx_verify_ms_per_tx", "每笔交易的验签时间", "毫秒（全部节点）", 1, None),
            ("cpu_cores_mean", "每个节点占用的 CPU", "核", 1, None),
        ], path=out / f"resources-{tag}", title="节点资源", where=where, **common))

        # C 组里单签和双签交易的确认时间分开看：排序规则不应让双签交易排在后面。
        c = cond[(cond["group"] == "C") & cond["latency_single_p50_mean"].notna() & cond["latency_dual_p50_mean"].notna()]
        if not c.empty:
            tiers = pd.concat([
                c.assign(_entity=t, p50_mean=c[f"latency_{t}_p50_mean"], p50_std=c[f"latency_{t}_p50_std"],
                         p95_mean=c[f"latency_{t}_p95_mean"], p95_std=c[f"latency_{t}_p95_std"])
                for t in ("single", "dual")
            ])
            made.append(figure([
                ("p50", "确认时间 P50", "毫秒", 1, None),
                ("p95", "确认时间 P95", "毫秒", 1, None),
            ], data=tiers, x="share", xlabel=xlabel, entities=["single", "dual"], colors=TIER_COLOR, names=TIER_NAME,
                path=out / f"latency-tier-{tag}", title="C 组内单签与双签交易的确认时间", where=where, note=note))

    # 同一种网络条件下有两个以上的到达率时，画吞吐随到达率的变化，每个占比一个小图。
    for netem, cond in agg[agg["rate"] > 0].groupby("netem"):
        if cond["rate"].nunique() < 2:
            continue
        shares = sorted(cond["share"].unique())[:5]
        fig, axes = plt.subplots(1, len(shares), figsize=(3.9 * len(shares) + 0.6, 4.3), squeeze=False, sharey=True)
        handles = labels = None
        for ax, share in zip(axes[0], shares):
            d = cond[cond["share"] == share].assign(_entity=lambda f: f["group"])
            drawn, _ = series_plot(ax, d, "rate", "confirmed_tps", groups, GROUP_COLOR, GROUP_NAME)
            style_axes(ax, f"长期仓单占比 {fmt(share)}%", "确认吞吐（笔每秒）" if ax is axes[0][0] else "")
            ax.set_xlabel("到达率（笔每秒）")
            lim = max(ax.get_xlim()[1], ax.get_ylim()[1])
            ax.plot([0, lim], [0, lim], color=INK2, linewidth=1.5, linestyle=(0, (6, 4)), zorder=2)
            if ax is axes[0][0]:
                ax.annotate("全部确认", (lim * 0.55, lim * 0.55), xytext=(-6, 8), textcoords="offset points",
                            ha="right", fontsize=9, color=INK2)
            if handles is None and drawn:
                handles, labels = ax.get_legend_handles_labels()
        header(fig, "吞吐随到达率的变化", network_text(netem), handles, labels)
        fig.tight_layout(rect=(0, 0, 1, 0.87))
        path = out / f"rate-sweep-{netem}"
        fig.savefig(path.with_suffix(".png"), dpi=200)
        fig.savefig(path.with_suffix(".pdf"))
        plt.close(fig)
        made.append(path.with_suffix(".png").name)
    return made


# ---------------------------------------------------------------------------
# 表。


def md_table(head, rows):
    lines = ["| " + " | ".join(head) + " |", "|" + "|".join("---" if i == 0 else "---:" for i in range(len(head))) + "|"]
    lines += ["| " + " | ".join(r) + " |" for r in rows]
    return "\n".join(lines)


def pm(row, metric, scale=1.0, digits=None):
    mean, std = row[f"{metric}_mean"] * scale, row[f"{metric}_std"] * scale
    if isinstance(mean, float) and math.isnan(mean):
        return "—"
    if isinstance(std, float) and (math.isnan(std) or std == 0):
        return fmt(mean, digits)
    return f"{fmt(mean, digits)} ± {fmt(std, digits)}"


def config_name(netem, rate, group, share):
    rate_text = "不限速" if rate == 0 else f"每秒 {fmt(rate)} 笔"
    net_text = "不限速网络" if netem == "none" else netem
    return f"{group} 组 {fmt(share)}%，{rate_text}，{net_text}"


def comparability(runs):
    """同一配置的各轮是否可以放在一起求均值：代码版本和运行参数是否相同。"""
    out = []
    keys = ["netem", "rate", "group", "share"]
    mixed, differing = [], []
    params = ["nodes", "duration_s", "warmup_s", "lanes", "sigcache_size"]
    for key, g in runs.groupby(keys):
        commits = sorted(c for c in g["commit"].unique() if c)
        if len(commits) > 1:
            mixed.append((key, commits))
        for col in params:
            vals = sorted(set(v for v in g[col] if not (isinstance(v, float) and math.isnan(v))))
            if len(vals) > 1:
                differing.append(f"{config_name(*key)} 的 {col} 有 {'、'.join(fmt(v) for v in vals)}")
    total = runs.groupby(keys).ngroups
    if mixed:
        by_set = {}
        for key, commits in mixed:
            by_set.setdefault(" + ".join(commits), []).append(config_name(*key))
        out.append("")
        out.append(f"{total} 种配置里有 {len(mixed)} 种的各轮不是同一个代码版本跑的，求均值时混在了一起：")
        for commits, names in sorted(by_set.items()):
            out.append(f"- {commits}：{len(names)} 种配置")
    elif any(runs["commit"] != ""):
        out.append("")
        out.append(f"{total} 种配置各自的各轮都是同一个代码版本跑的。")
    if differing:
        out.append("")
        out.append("下面这些配置的各轮运行参数不同，不该放在一起求均值：" + "；".join(differing) + "。")
    else:
        out.append("")
        out.append("同一配置各轮的节点数、窗口长度、预热时间、序列条数和验签缓存容量相同。")
    return out


def overloaded(cond, rate):
    """固定到达率下没有达到目标的配置。"""
    if rate <= 0:
        return []
    rows = cond[cond["sent_tps_mean"] < 0.95 * rate]
    return [f"{r['group']} 组 {fmt(r['share'])}%（实际每秒 {fmt(r['sent_tps_mean'], 1)} 笔）"
            for _, r in rows.sort_values(["group", "share"]).iterrows()]


def make_tables(runs, agg, probe_max, set_aside, excluded=()):
    out = ["# 实验结果汇总", ""]
    out.append(f"共 {len(runs)} 次运行，{runs['nodes'].iloc[0]} 个节点，测量窗口 {fmt(runs['duration_s'].iloc[0])} 秒。"
               "表里的数是同一配置各轮的均值，± 后面是标准差。")
    commits = sorted(c for c in runs["commit"].unique() if c)
    if commits:
        out.append("")
        out.append("节点代码版本：" + "、".join(commits) + "。"
                   + ("其中带 dirty 的运行用了没提交的代码。" if any("dirty" in c for c in commits) else ""))
    out += comparability(runs)
    load = runs["host_load"].dropna()
    if len(load):
        out.append("")
        out.append(f"每次运行开始前宿主机一分钟平均负载：最小 {load.min():.1f}，中位 {load.median():.1f}，最大 {load.max():.1f}。")
    probe = runs["probe_us"].dropna()
    if len(probe):
        out.append("")
        line = (f"共识验签（ML-DSA-65）平均每次用时：最小 {probe.min():.0f} 微秒，中位 {probe.median():.0f}，"
                f"最大 {probe.max():.0f}。这个数只随机器快慢变化")
        if probe_max > 0:
            slow = runs[runs["probe_us"] > probe_max]
            line += f"，超过 {probe_max:.0f} 微秒的运行算受了宿主机上别的程序干扰。"
            line += (f"表里有 {len(slow)} 次受干扰的运行：" + "、".join(slow["run"]) + "。" if len(slow)
                     else "表里没有受干扰的运行。")
            if set_aside:
                line += f"另有 {set_aside} 遍受干扰的结果已被重跑的结果替换，原件在 _disturbed/ 下。"
        else:
            line += "。"
        out.append(line)
    if excluded:
        out.append("")
        out.append("另有一些运行没有计入汇总：" + "、".join(f"{name}/ 下 {n} 次" for name, n in excluded)
                   + "。原因写在各目录的“说明.txt”里。")
    changed = runs[runs["blocks_after_round_0"] > 0]
    if len(changed):
        out.append("")
        out.append(f"有 {len(changed)} 次运行里出现过换轮：" + "、".join(changed["run"]) + "。")
    bad = runs[(runs["reject_rate"] > 0) | (runs["timeout_rate"] > 0) | runs["workload_exhausted"] | (runs["dead_lanes"] > 0)
               | (runs["lost_replies"] > 0)]
    if len(bad):
        out.append("")
        out.append(f"有 {len(bad)} 次运行出现了被拒绝、超时、提交没有得到答复或负载提前发完的情况：" + "、".join(bad["run"]) + "。")
    for (netem, rate), cond in agg.groupby(["netem", "rate"]):
        out += ["", f"## {condition_text(rate, netem)}", ""]
        rows = []
        for _, r in cond.sort_values(["group", "share"]).iterrows():
            rows.append([
                f"{r['group']} 组，{fmt(r['share'])}%", str(int(r["rounds"])),
                pm(r, "sent_tps", digits=1),
                pm(r, "confirmed_tps", digits=1), pm(r, "latency_p50", digits=0), pm(r, "latency_p95", digits=0),
                pm(r, "avg_sig_bytes", digits=0), pm(r, "avg_tx_bytes", digits=0), pm(r, "ledger_bytes_per_tx", digits=0),
                pm(r, "commit_share", 100, 2), pm(r, "avg_block_fill", 100, 1),
            ])
        out.append(md_table(["配置", "轮数", "实际发送（笔每秒）", "确认吞吐（笔每秒）", "P50（毫秒）", "P95（毫秒）",
                             "签名（字节每笔）", "交易（字节每笔）", "账本（字节每笔）", "证书占比（%）", "区块装满（%）"], rows))
        over = overloaded(cond, rate)
        if over:
            out += ["", f"**没有达到每秒 {fmt(rate)} 笔的配置：" + "、".join(over) + "。** 这些配置处在过载状态："
                    "发送要等上一笔确认，被迫慢了下来。它们的确认时间反映的是排队，"
                    "不能和达到了目标到达率的配置当作同一负载下的延迟来比较；能比较的是各组能否维持这个到达率。"]
        out.append("")
        rows = []
        for _, r in cond.sort_values(["group", "share"]).iterrows():
            rows.append([
                f"{r['group']} 组，{fmt(r['share'])}%",
                pm(r, "p2p_out_bytes_per_tx", digits=0), pm(r, "p2p_out_mbps_mean", digits=2),
                pm(r, "tx_verify_ms_per_tx", digits=3), pm(r, "tx_verify_cpu_share", 100, 1),
                pm(r, "cpu_cores_mean", digits=2), pm(r, "cpu_ms_per_tx", digits=2),
                pm(r, "sync_write_ms_mean", digits=1), pm(r, "sync_write_ms_max", digits=0),
                pm(r, "avg_block_interval_ms", digits=0),
                pm(r, "blocks_after_round_0", digits=1), pm(r, "starved_sends", digits=0),
                pm(r, "reject_rate", 100, 2), pm(r, "timeout_rate", 100, 2),
            ])
        out.append(md_table(["配置", "节点间流量（字节每笔）", "每节点发出（Mbit/s）", "验签（毫秒每笔）", "验签耗时／CPU 时间（%）",
                             "每节点 CPU（核）", "CPU（毫秒每笔）", "同步写入（毫秒每次）", "最久的一次写入（毫秒）",
                             "出块间隔（毫秒）", "换过轮的区块", "推迟的发送", "拒绝率（%）", "超时率（%）"], rows))

        out += ["", "“验签耗时／CPU 时间”的分子是验签调用前后的墙上时间，分母是进程的 CPU 时间，口径不同。"
                "CPU 不够用时线程等待调度的时间也算进了分子，这个比值会偏高，只用于同一条件下各组之间比较。"]

        # C 组的单签与双签交易。
        c = cond[(cond["group"] == "C") & cond["latency_dual_p50_mean"].notna() & cond["latency_single_p50_mean"].notna()]
        if not c.empty:
            out += ["", "C 组内单签与双签交易的确认时间（毫秒）：", ""]
            rows = [[f"{fmt(r['share'])}%", pm(r, "latency_single_p50", digits=0), pm(r, "latency_dual_p50", digits=0),
                     pm(r, "latency_single_p95", digits=0), pm(r, "latency_dual_p95", digits=0)]
                    for _, r in c.sort_values("share").iterrows()]
            out.append(md_table(["长期仓单占比", "单签 P50", "双签 P50", "单签 P95", "双签 P95"], rows))

        # C 相对 B。
        b = cond[cond["group"] == "B"].set_index("share")
        cc = cond[cond["group"] == "C"].set_index("share")
        shared = [s for s in cc.index if s in b.index]
        if shared:
            out += ["", "C 组相对 B 组的变化（负数表示减少）：", ""]
            cols = [("avg_sig_bytes", "签名字节"), ("avg_tx_bytes", "交易字节"), ("ledger_bytes_per_tx", "账本字节"),
                    ("p2p_out_bytes_per_tx", "节点间流量"), ("tx_verify_ms_per_tx", "验签时间"),
                    ("latency_p50", "P50"), ("latency_p95", "P95"), ("confirmed_tps", "确认吞吐")]
            rows = []
            for s in sorted(shared):
                row = [f"{fmt(s)}%"]
                for metric, _ in cols:
                    base, val = b.loc[s, f"{metric}_mean"], cc.loc[s, f"{metric}_mean"]
                    row.append("—" if not base or math.isnan(base) or math.isnan(val) else f"{(val - base) / base * 100:+.1f}%")
                expect = SIG_SINGLE + SIG_SLH * s / 100
                row.append(f"{fmt(expect, 0)} / {fmt(cc.loc[s, 'avg_sig_bytes_mean'], 0)}")
                rows.append(row)
            out.append(md_table(["长期仓单占比"] + [name for _, name in cols] + ["签名字节：算式 / 实测"], rows))
            out += ["", "算式是 2,420 + 7,856 × 占比。实测按窗口内确认的交易计，窗口里双签交易的实际占比与名义占比"
                    "有一点出入，窗口越长越接近。"]
            # 固定到达率下，对比的两边有一边没跟上时，延迟和吞吐的差别不是同一负载下的差别。
            if rate > 0:
                lagging = []
                for s in sorted(shared):
                    for name, tbl in (("B 组", b), ("C 组", cc)):
                        if tbl.loc[s, "sent_tps_mean"] < 0.95 * rate:
                            lagging.append(f"{fmt(s)}% 这一行的 {name}")
                if lagging:
                    out += ["", "**" + "、".join(lagging) + f"没有达到每秒 {fmt(rate)} 笔。** 这样的行里，P50、P95 和确认吞吐"
                            "两栏比的是“一边跟得上、一边跟不上”，不是同一负载下的延迟和吞吐；字节和验签时间各栏不受影响。"]
    return "\n".join(out) + "\n"


def main():
    if len(sys.argv) not in (2, 3):
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    root = pathlib.Path(sys.argv[1])
    probe_max = float(sys.argv[2]) if len(sys.argv) == 3 else 235.0
    set_aside = len(list((root / "_disturbed").glob("*/summary.json")))
    runs = load_runs(root)
    if runs.empty:
        print(f"{root} 下没有找到任何 summary.json", file=sys.stderr)
        sys.exit(1)
    out = root / "analysis"
    out.mkdir(exist_ok=True)
    setup_fonts()

    runs.to_csv(out / "runs.csv", index=False)
    agg = aggregate(runs)
    agg.to_csv(out / "summary.csv", index=False)
    # 除了受干扰被替换的，结果目录里以下划线开头的子目录放的也是不计入汇总的运行。
    excluded = []
    for d in sorted(q for q in root.glob("_*") if q.is_dir() and q.name != "_disturbed"):
        n = len(list(d.glob("*/summary.json")))
        if n:
            excluded.append((d.name, n))
    (out / "tables.md").write_text(make_tables(runs, agg, probe_max, set_aside, excluded), encoding="utf-8")
    figures = make_figures(agg, out)

    print(f"汇总了 {len(runs)} 次运行，{len(agg)} 种配置")
    print(f"输出目录    {out}")
    print("表          runs.csv  summary.csv  tables.md")
    print("图          " + "  ".join(figures))


if __name__ == "__main__":
    main()
