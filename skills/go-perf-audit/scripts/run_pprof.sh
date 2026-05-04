#!/usr/bin/env bash
# run_pprof.sh — 包好 pprof 採樣指令
#
# 用法:
#   run_pprof.sh baseline <pprof-host>           # 採 baseline,預設 30 秒
#   run_pprof.sh analyze <out-dir> <pprof-host>  # 分析 out-dir 下的 pprof 樣本
#
# pprof-host 可以是 host:port,例如 localhost:6060

set -euo pipefail

CMD="${1:-}"

case "$CMD" in
  baseline)
    HOST="${2:-localhost:6060}"
    OUT="${OUT_DIR:-out/baseline}"
    DURATION="${DURATION:-30}"

    mkdir -p "$OUT"
    echo "→ baseline 採樣中($DURATION 秒)"

    # CPU(會 block $DURATION 秒)
    curl -sS -o "$OUT/cpu.pprof" \
      "http://${HOST}/debug/pprof/profile?seconds=${DURATION}" &
    CPU_PID=$!

    # 同時 snapshot 其他
    curl -sS -o "$OUT/heap.pprof"      "http://${HOST}/debug/pprof/heap"
    curl -sS -o "$OUT/allocs.pprof"    "http://${HOST}/debug/pprof/allocs"
    curl -sS -o "$OUT/goroutine.pprof" "http://${HOST}/debug/pprof/goroutine"
    curl -sS -o "$OUT/goroutine.txt"   "http://${HOST}/debug/pprof/goroutine?debug=2"
    curl -sS -o "$OUT/block.pprof"     "http://${HOST}/debug/pprof/block"     || true
    curl -sS -o "$OUT/mutex.pprof"     "http://${HOST}/debug/pprof/mutex"     || true

    wait $CPU_PID
    echo "✓ 樣本存到 $OUT/"
    ;;

  analyze)
    SRC="${2:?需要 out-dir}"
    HOST="${3:-localhost:6060}"

    if [[ ! -d "$SRC" ]]; then
      echo "找不到 $SRC" >&2
      exit 1
    fi

    cd "$SRC"
    echo "→ 產 SVG 火焰圖與 top 列表"

    for f in cpu.pprof heap.pprof allocs.pprof block.pprof mutex.pprof; do
      [[ -s "$f" ]] || continue
      base="${f%.pprof}"
      go tool pprof -svg "$f" > "${base}.svg" 2>/dev/null || echo "  (跳過 $f svg)"
      go tool pprof -top -nodecount=30 "$f" > "${base}-top.txt" 2>/dev/null || echo "  (跳過 $f top)"
      echo "  ✓ ${base}.svg / ${base}-top.txt"
    done

    if [[ -s goroutine.pprof ]]; then
      go tool pprof -top -nodecount=20 goroutine.pprof > goroutine-top.txt 2>/dev/null || true
    fi

    echo "✓ 分析完成。建議在另一個 terminal 跑互動式介面看細節:"
    echo "  go tool pprof -http=:9090 $SRC/cpu.pprof"
    ;;

  *)
    cat <<'EOF' >&2
用法:
  run_pprof.sh baseline <host>           # 採 baseline 樣本
  run_pprof.sh analyze <dir> <host>      # 對 dir 下的 .pprof 產 SVG + top.txt

環境變數:
  OUT_DIR    baseline 輸出位置(預設 out/baseline)
  DURATION   CPU profile 秒數(預設 30)
EOF
    exit 2
    ;;
esac
