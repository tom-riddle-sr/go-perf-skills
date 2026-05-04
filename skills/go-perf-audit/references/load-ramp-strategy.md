# Ramp 漸進式壓測策略

## 為何用 ramp 而不是固定 QPS

固定 QPS 壓測(像直接打 5000 req/s 五分鐘)只回答「能不能扛 5000」,回答不了「上限在哪」。Ramp 從低逐步爬升,中途讓系統穩定一段時間採樣,既能找出**邊界值**(打爆點),又能在每一階看到**穩定運作的平均值**,符合使用者要的「壓測邊界值 + 運作平均」雙產出。

## 階梯設計

預設策略,可在 `ramp_load.go` 命令列調整:

| 參數 | 預設 | 說明 |
| --- | --- | --- |
| `--start` | 100 | 起步並發 |
| `--step` | 500 | 每階加多少並發 |
| `--interval` | 30s | 每階維持時間(讓 metric 穩定) |
| `--max` | 100000 | 並發上限(使用者要求的 10 萬) |
| `--break-p99-ms` | 1000 | P99 超過就停 |
| `--break-error-pct` | 5 | 錯誤率超過就停 |
| `--break-no-growth-secs` | 30 | QPS 連續 N 秒不再隨並發成長就停(飽和) |

按這個預設,從 100 爬到 10 萬大概要 200 階 × 30 秒 = 100 分鐘。實際絕大多數服務在 5000~50000 之間就會打爆,通常 30 分鐘內結束。

## 為什麼每階要 30 秒

兩個原因:

1. **GC 週期**:Go GC 通常 2-10 秒一次。少於一輪 GC 看到的數字會偏樂觀(還沒 GC 還沒見實際 heap 壓力)。
2. **指標收斂**:histogram 採樣需要足夠樣本才能算出穩定的 P99。一階 30 秒 × 假設 1000 QPS = 3 萬樣本,P99 才有意義。

如果服務 QPS 很低(< 100),把 interval 調長到 60s 或 120s。

## 並發 vs QPS

腳本控的是「並發 worker 數」(同時打的 connection 數),不是「目標 QPS」。原因:目標 QPS 模式在被測物撐不住時會堆積請求(client side queue),指標失真。並發模式是「N 個 worker 各自打,打完一個下一個」,被測物的回應時間變慢時 QPS 自然下降,正好反映真實狀況。

換算:當每階穩定下來,實測 QPS ≈ 並發數 / 平均 latency。

## 中止條件(三選一觸發)

腳本每階結束時檢查:

1. **P99 latency 超過 `--break-p99-ms`**:延遲炸了
2. **Error rate 超過 `--break-error-pct`**:錯誤率太高
3. **QPS 連續 `--break-no-growth-secs` 秒不再成長**:飽和(再加 worker 也沒用,反映服務已經到上限)

任一觸發就停,標記前一階為 `peak`,自動採 pprof CPU + heap。

## pprof 採樣時機

不要在每一階都採 pprof:CPU profile 本身會有 5% 額外負擔,每階都採會干擾測量。腳本只在兩個時機自動採:

- **第一階(`stage-1`)**:服務剛開始接到流量、最低負載狀況
- **`peak` 階(打爆前最後一階)**:壓力最大的瞬間

中間若想多採,手動下:

```bash
curl -o /tmp/cpu-stage-N.pprof "http://<host>:6060/debug/pprof/profile?seconds=30"
```

## 邊界值的解讀

ramp 結束後我們會有兩個關鍵數字:

- **打爆並發數**(中止條件觸發時的並發)
- **打爆 QPS**(觸發時實測 QPS)

這兩個是「上限」,但**不是建議運轉值**。建議運轉值通常取打爆 QPS 的 60-70%,留 buffer 應付突發。

報告裡標明三個值:

| 名稱 | 取值 | 含意 |
| --- | --- | --- |
| 邊界值 | ramp 觸發中止時的 QPS | 系統絕對上限 |
| 建議運轉值 | 邊界值 × 0.6 | 留 40% buffer 的安全工作點 |
| 平均運作值 | 中段穩定階(P99 < 200ms 那幾階)QPS 平均 | 「正常順暢」狀態的 QPS |

## 客戶端瓶頸怎麼辨識

如果壓測機 CPU 100%、network 100%、或 file descriptor 用完了,測到的「打爆」是壓測機自己爆,不是被測服務。怎麼判斷:

- 壓測機 `top` 看 CPU
- `ulimit -n` 看 fd 上限,跑前 `ulimit -n 1000000`
- 看被測服務的 `http_in_flight_requests` gauge:如果這個沒成長到符合預期(例如下了 10000 並發,服務只看到 2000 in-flight),代表 client side 卡住了

10 萬並發要從一台機器打出去,通常需要:

```bash
ulimit -n 1000000
sysctl -w net.core.somaxconn=65535
sysctl -w net.ipv4.ip_local_port_range="10000 65535"
sysctl -w net.ipv4.tcp_tw_reuse=1
```

腳本會在啟動時 `ulimit -n` 自查並警告,但 sysctl 那層需要使用者自己 sudo。

## 環境檢查清單

跑 ramp 前確認:

- [ ] 不是 production
- [ ] 被測服務的 DB / cache / 外部依賴是專屬測試環境(不會影響別人)
- [ ] 壓測機跟服務同網段(避免 internet latency 干擾)
- [ ] `ulimit -n` 夠大
- [ ] 服務啟動後跑了至少 1 分鐘(JIT、cache warm-up)再開始
