#!/usr/bin/env python3
"""
generate_report.py — 把 ramp 與 pprof 的產物合進 report-template.md。

用法:
    python3 generate_report.py \
        --ramp out/ramp/ \
        --pprof out/pprof/ \
        --baseline out/baseline/ \
        --template assets/report-template.md \
        --out report-YYYYMMDD-HHMM.md \
        [--target-qps 5000]   # 預期業務量
        [--monthly-cost 250]  # 月雲費($),沒給用預設機型估
        [--slo-p99-ms 500]    # SLO P99 目標,預設 500
        [--slo-error-pct 0.1] # SLO 錯誤率目標 %,預設 0.1

不需外部套件,純 stdlib。
"""

import argparse
import json
import os
import sys
from datetime import datetime
from pathlib import Path


def load_summary(ramp_dir: Path) -> dict:
    p = ramp_dir / "summary.json"
    if not p.exists():
        sys.exit(f"找不到 {p},是否 ramp_load.go 沒跑完?")
    return json.loads(p.read_text())


def load_baseline_metrics(baseline_dir: Path) -> str:
    """baseline 的 metrics 文字,塞進附錄。"""
    f = baseline_dir / "metrics.txt"
    if f.exists():
        return f.read_text()
    return "(無 baseline metrics)"


def load_pprof_top(path: Path) -> str:
    if path.exists():
        return path.read_text()
    return f"(找不到 {path.name})"


def find_stable_stages(stages: list[dict], slo_p99_ms: float) -> list[dict]:
    """穩定階 = P99 < SLO 且 error < 0.5%。"""
    return [s for s in stages if s.get("p99_ms", 0) < slo_p99_ms and s.get("error_pct", 0) < 0.5]


def compute_business(summary: dict, target_qps: float | None,
                     monthly_cost: float, slo_p99_ms: float, slo_err_pct: float) -> dict:
    stages = summary.get("stages", [])
    if not stages:
        return {}

    peak = stages[-1] if stages else {}
    last_stable_qps = summary.get("peak_qps", 0)
    boundary_qps = peak.get("qps", last_stable_qps)
    suggested_qps = last_stable_qps * 0.6 if last_stable_qps else 0

    stable = find_stable_stages(stages, slo_p99_ms)
    avg_qps = sum(s["qps"] for s in stable) / len(stable) if stable else 0

    # cost
    cost_per_req = (monthly_cost / (avg_qps * 30 * 86400)) if avg_qps > 0 else 0

    # capacity
    headroom_pct = ((suggested_qps - avg_qps) / suggested_qps * 100) if suggested_qps > 0 else 0
    target_buffer_pct = 0.0
    target_status = "未提供 --target-qps,使用平均運作值 × 3 假設"
    effective_target = target_qps or (avg_qps * 3)
    if suggested_qps > 0:
        target_buffer_pct = ((suggested_qps - effective_target) / suggested_qps * 100)
    if effective_target > suggested_qps:
        target_status = f"⚠ 預期 {effective_target:.0f} QPS 已超過建議運轉 {suggested_qps:.0f},需要擴容或優化"
    else:
        target_status = f"✓ 預期 {effective_target:.0f} QPS 在建議運轉值內,buffer {target_buffer_pct:.0f}%"

    # SLO
    slo_rows = []
    for label, qps in [("平均運作", avg_qps), ("建議運轉", suggested_qps),
                       ("預期業務量", effective_target), ("邊界", boundary_qps)]:
        # 找最接近這個 QPS 的 stage
        closest = min(stages, key=lambda s: abs(s.get("qps", 0) - qps)) if stages else None
        if not closest:
            continue
        p99 = closest.get("p99_ms", 0)
        err = closest.get("error_pct", 0)
        ok = p99 < slo_p99_ms and err < slo_err_pct
        slo_rows.append({
            "label": label, "qps": qps, "p99": p99, "err": err,
            "status": "🟢 達標" if ok else "🔴 不達標"
        })

    return {
        "boundary_qps": boundary_qps,
        "boundary_concurrency": peak.get("concurrency", 0),
        "suggested_qps": suggested_qps,
        "avg_qps": avg_qps,
        "cost_per_req": cost_per_req,
        "monthly_cost": monthly_cost,
        "headroom_pct": headroom_pct,
        "target_qps": effective_target,
        "target_status": target_status,
        "slo_rows": slo_rows,
        "break_reason": summary.get("break_reason", ""),
    }


def render_stages_table(stages: list[dict]) -> str:
    rows = ["| stage | 並發 | QPS | err% | P50 | P95 | P99 | goroutines | heap MB |",
            "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |"]
    for s in stages:
        rows.append(
            f"| {s.get('stage', '')} | {s.get('concurrency', 0)} | "
            f"{s.get('qps', 0):.0f} | {s.get('error_pct', 0):.2f} | "
            f"{s.get('p50_ms', 0):.0f} | {s.get('p95_ms', 0):.0f} | {s.get('p99_ms', 0):.0f} | "
            f"{s.get('goroutines', 0):.0f} | {s.get('heap_mb', 0):.0f} |"
        )
    return "\n".join(rows)


def render_slo_table(rows: list[dict]) -> str:
    out = ["| 場景 | QPS | P99 ms | error % | 狀態 |",
           "| --- | ---: | ---: | ---: | --- |"]
    for r in rows:
        out.append(f"| {r['label']} | {r['qps']:.0f} | {r['p99']:.0f} | {r['err']:.2f} | {r['status']} |")
    return "\n".join(out)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--ramp", required=True)
    ap.add_argument("--pprof", default="")
    ap.add_argument("--baseline", default="")
    ap.add_argument("--template", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--target-qps", type=float, default=None)
    ap.add_argument("--monthly-cost", type=float, default=125.0,
                    help="月雲費($),預設 125 = c6i.xlarge × 1")
    ap.add_argument("--slo-p99-ms", type=float, default=500)
    ap.add_argument("--slo-error-pct", type=float, default=0.1)
    args = ap.parse_args()

    ramp_dir = Path(args.ramp)
    template = Path(args.template).read_text()
    summary = load_summary(ramp_dir)
    biz = compute_business(summary, args.target_qps, args.monthly_cost,
                           args.slo_p99_ms, args.slo_error_pct)

    pprof_dir = Path(args.pprof) if args.pprof else (ramp_dir / "peak")
    cpu_top = load_pprof_top(pprof_dir / "cpu-top.txt")
    heap_top = load_pprof_top(pprof_dir / "heap-top.txt")
    goroutine_txt = load_pprof_top(pprof_dir / "goroutine.txt")

    placeholders = {
        "{{TIMESTAMP}}": datetime.now().strftime("%Y-%m-%d %H:%M"),
        "{{BREAK_REASON}}": biz.get("break_reason", ""),
        "{{BOUNDARY_QPS}}": f"{biz.get('boundary_qps', 0):.0f}",
        "{{BOUNDARY_CONCURRENCY}}": f"{biz.get('boundary_concurrency', 0)}",
        "{{SUGGESTED_QPS}}": f"{biz.get('suggested_qps', 0):.0f}",
        "{{AVG_QPS}}": f"{biz.get('avg_qps', 0):.0f}",
        "{{COST_PER_REQ}}": f"{biz.get('cost_per_req', 0):.6f}",
        "{{MONTHLY_COST}}": f"{biz.get('monthly_cost', 0):.0f}",
        "{{HEADROOM_PCT}}": f"{biz.get('headroom_pct', 0):.0f}",
        "{{TARGET_QPS}}": f"{biz.get('target_qps', 0):.0f}",
        "{{TARGET_STATUS}}": biz.get("target_status", ""),
        "{{SLO_P99_MS}}": f"{args.slo_p99_ms:.0f}",
        "{{SLO_ERROR_PCT}}": f"{args.slo_error_pct:.2f}",
        "{{SLO_TABLE}}": render_slo_table(biz.get("slo_rows", [])),
        "{{STAGES_TABLE}}": render_stages_table(summary.get("stages", [])),
        "{{CPU_TOP}}": cpu_top,
        "{{HEAP_TOP}}": heap_top,
        "{{GOROUTINE_TXT}}": goroutine_txt[:5000] + ("\n... (截斷)" if len(goroutine_txt) > 5000 else ""),
    }
    out = template
    for k, v in placeholders.items():
        out = out.replace(k, str(v))

    Path(args.out).write_text(out)
    print(f"✓ 報告寫入 {args.out}")
    print(f"  邊界 QPS: {biz.get('boundary_qps', 0):.0f}")
    print(f"  建議運轉: {biz.get('suggested_qps', 0):.0f}")
    print(f"  平均運作: {biz.get('avg_qps', 0):.0f}")
    print(f"  打爆原因: {biz.get('break_reason', '')}")


if __name__ == "__main__":
    main()
