---
name: go-perf-audit
description: 對 Go 服務做端到端效能稽核 — 用 pprof 找 CPU/記憶體/goroutine 瓶頸,用 Prometheus client_golang 收 RED 指標,用內建的 Go 漸進式壓測腳本(ramp 到打爆,上限 10 萬同時連線)找出系統承載邊界,最後產一份含技術瓶頸+業務評估(成本、容量、SLO 影響、優化 ROI)的整合報告。當使用者提到 pprof、效能、瓶頸、壓測、benchmark、profiling、QPS 上限、容量規劃、Go 服務跑得慢、找出哪裡卡住、系統能撐多少人、metric 報告、業務評估、效能報告 等任一情境時都該觸發此 skill,即使他沒明講要做完整稽核。
---

# go-perf-audit

對 Go 服務做完整效能稽核並產報告。流程是固定的六步,工具棧固定:**pprof + Prometheus client_golang + 自帶 Go ramp 壓測腳本**。

## 何時用

使用者描述像是:

- 「我的 API 怎麼這麼慢」「找一下瓶頸」
- 「壓測一下看 QPS 上限」「能撐多少人」
- 「給我一份效能報告」「做容量規劃」
- 「pprof 看一下」「memory leak?」

不要等使用者明確說「做稽核」。只要意圖落在「找 Go 服務跑不快/不知道極限/想要報告」這範圍,就走這個 skill 的完整流程。

## 前置確認

開工前先跟使用者確認 4 件事(若有缺,問):

1. **Target endpoint**:要打哪個 URL(例如 `http://localhost:8080/api/orders`)。
2. **服務的 source code 路徑**:要在程式碼裡埋 metric 跟啟用 pprof handler。
3. **打的 payload**:GET 還是 POST、body 長什麼樣。
4. **可接受的「打爆」判準**:預設是 P99 > 1s **或** error rate > 5% **或** 連續 30 秒 QPS 不再隨並發數成長。使用者可調。

## 工作流(六步)

### Step 1 — 埋設(instrumentation)

在使用者的 Go 服務裡加兩樣東西:

1. **pprof handler**:`net/http/pprof` 的 `import _ "net/http/pprof"` + 確保 `/debug/pprof/*` 對外可達。
2. **Prometheus 指標**:RED(rate / errors / duration)+ Go runtime collector。

抄 `assets/metrics-init-snippet.go` 進使用者的 main / router 設定處,需要時改 import 路徑。詳細變體(gin / echo / fiber / 純 net/http)看 `references/prometheus-metrics.md`。

完成後請使用者重啟服務並確認:

- `curl http://<host>/debug/pprof/` 回 HTML 列表
- `curl http://<host>/metrics` 回 Prometheus 格式文字

### Step 2 — Baseline 採樣(無負載)

服務剛啟動、沒有人流的狀態,採 30 秒 baseline:

```bash
bash scripts/run_pprof.sh baseline <host>
curl -s http://<host>/metrics > out/baseline-metrics.txt
```

把產出放在 `out/baseline/`。這是後面比對的對照組,不要省。

### Step 3 — 漸進式壓測(ramp 到打爆)

跑 `scripts/ramp_load.go`,以階梯方式升並發:從低開始,每階維持一段時間,觀察 metric。並發上限 10 萬。

```bash
go run scripts/ramp_load.go \
  --target http://<host>/api/orders \
  --method POST --body '{"item_id":1}' \
  --start 100 --step 500 --interval 30s --max 100000 \
  --break-p99-ms 1000 --break-error-pct 5 \
  --metrics http://<host>/metrics \
  --out out/ramp/
```

腳本會在每階結束時:

- 從 `/metrics` 抓 RED + runtime 指標,寫進 `out/ramp/stage-<N>.json`
- 達到任一中止條件(P99 / 錯誤率 / 飽和)就停,記下「邊界並發數」
- 同時間在邊界附近的階梯自動觸發 pprof CPU + heap 採樣(30 秒)

ramp 策略與調整看 `references/load-ramp-strategy.md`。

### Step 4 — Profiling 深入分析

從 ramp 結束位置(打爆前最後一個穩定階)的 pprof 樣本切入:

```bash
bash scripts/run_pprof.sh analyze out/ramp/peak/ <host>
```

這會產出:

- `cpu.svg` / `cpu.txt` — CPU 火焰圖 + top 函式
- `heap.svg` / `heap.txt` — heap 配置
- `goroutine.txt` — goroutine stack(找 leak / blocking)
- `block.txt` / `mutex.txt` — 競爭點(若有開 block/mutex profile rate)

逐一看,標出 top 3 嫌疑點。pprof 操作細節與判讀心法看 `references/pprof-workflow.md`。

### Step 5 — 業務評估

把技術數據翻譯成商業語言。**這步是這個 skill 的差異化重點**,不要跳過。

四個面向:

1. **成本**:當前 QPS 的 $/req,以及打到上限時的單位成本
2. **容量**:現有資源的 QPS 上限、距離預期業務量還有多少 buffer
3. **SLO 影響**:對照常見 SLO(P99 < X ms、錯誤率 < Y%),目前達成度
4. **優化 ROI**:依 pprof 找出的 top 3 嫌疑點,各自估「修了能省多少 / 推多少」並排序

計算公式、模板、推算方式看 `references/business-evaluation.md`。

如果使用者沒給「期待業務量」「預算」「SLO 目標」,用合理預設值並在報告裡明確標註(例如「SLO 預設使用業界常見 P99 < 500ms,請依貴司實際 SLA 調整」)。

### Step 6 — 產報告

用 `assets/report-template.md` 為骨架,跑 `scripts/generate_report.py`:

```bash
python3 scripts/generate_report.py \
  --baseline out/baseline/ \
  --ramp out/ramp/ \
  --pprof out/pprof/ \
  --template assets/report-template.md \
  --out report-$(date +%Y%m%d-%H%M).md
```

報告分七節:摘要 / 環境 / 邊界值與運作平均 / pprof 瓶頸 Top 3 / 業務評估(成本/容量/SLO/ROI)/ 建議行動 / 附錄(完整數據)。

把最終報告 `.md` 給使用者,並在 chat 摘要前三大發現(技術 + 業務各一句),不要把整份報告貼進 chat。

## 產出位置

預設所有產物都放在使用者目前目錄的 `./perf-audit-<timestamp>/`,結構:

```
perf-audit-20260504-1530/
├── out/
│   ├── baseline/
│   ├── ramp/
│   │   ├── stage-1.json … stage-N.json
│   │   └── peak/         (打爆前的 pprof 樣本)
│   └── pprof/
│       ├── cpu.svg
│       ├── heap.svg
│       └── ...
└── report-20260504-1530.md
```

## 不要做的事

- **不要在 production 直接跑 ramp 壓測**。pprof 的 CPU profile 本身會有約 5% 額外負擔,ramp 到打爆會直接拖垮服務。建議在 staging 或專屬測試環境。在 production 環境只能用 pprof 短暫採樣(30 秒以內)+ 看現有流量的 metric。動工前先跟使用者確認環境,不確定就問。
- **不要省 baseline**。沒有對照組的數字無法判讀。
- **不要只給技術數據**。業務評估那節是這個 skill 的價值所在。即使使用者沒明說要,也要產出。
- **不要在 chat 裡把整份報告貼出來**。產 `.md` 檔給使用者,chat 只貼摘要。

## 引用文件

- `references/pprof-workflow.md` — pprof 操作細節、各種 profile 怎麼判讀、常見 pattern
- `references/prometheus-metrics.md` — Prometheus client_golang 埋點,各 framework (gin/echo/fiber/net-http) 的接法
- `references/load-ramp-strategy.md` — Ramp 階梯怎麼設、邊界判定、pprof 何時插入採樣
- `references/business-evaluation.md` — 成本/容量/SLO/ROI 的計算方式與報告語氣

## 使用的 script / asset

- `scripts/run_pprof.sh` — 包好 pprof 採樣指令,baseline 跟 analyze 兩個子命令
- `scripts/ramp_load.go` — 漸進式壓測,純 stdlib,不依賴外部工具
- `scripts/generate_report.py` — 把所有 out/ 的數據合進 report-template.md
- `assets/metrics-init-snippet.go` — Prometheus + pprof 埋點程式碼片段
- `assets/report-template.md` — 報告骨架
