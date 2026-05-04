# pprof 操作細節與判讀

## 啟用 pprof endpoint

最簡單的方式是 blank import:

```go
import _ "net/http/pprof"
```

這會把 handler 註冊到 `http.DefaultServeMux`。如果服務用自己的 mux(gin/echo/fiber 都是),要手動把 `net/http/pprof` 的 handler 接上,或開一個獨立 port:

```go
go func() {
    log.Println(http.ListenAndServe("localhost:6060", nil))
}()
```

獨立 port 的好處:pprof 不暴露在對外的 service port,生產環境較安全。

### Block / mutex profile 預設關著

要看鎖競爭跟 channel block,得在程式啟動時打開:

```go
import "runtime"

func init() {
    runtime.SetBlockProfileRate(1)       // 1 = 採每一次 block
    runtime.SetMutexProfileFraction(1)   // 1 = 採每一次競爭
}
```

採樣率高會有效能損耗,平時關掉、跑稽核時才開。

## 各種 profile 用途與採法

| Profile | 路徑 | 採法 | 用來找 |
| --- | --- | --- | --- |
| CPU | `/debug/pprof/profile?seconds=30` | 30 秒採樣,wall-clock | 哪個函式吃 CPU |
| Heap | `/debug/pprof/heap` | snapshot,即時 | 記憶體配置熱點、leak |
| Goroutine | `/debug/pprof/goroutine` | snapshot | goroutine 數量爆炸、stuck |
| Block | `/debug/pprof/block` | snapshot | channel / sync.Cond 等待 |
| Mutex | `/debug/pprof/mutex` | snapshot | sync.Mutex 競爭 |
| Allocs | `/debug/pprof/allocs` | snapshot,累計配置 | GC 壓力的源頭 |

採樣指令範本:

```bash
# CPU(會等 30 秒)
go tool pprof -output cpu.pprof http://localhost:6060/debug/pprof/profile?seconds=30

# Heap(立即)
go tool pprof -output heap.pprof http://localhost:6060/debug/pprof/heap

# 火焰圖(SVG)
go tool pprof -svg cpu.pprof > cpu.svg
go tool pprof -svg heap.pprof > heap.svg

# top 列表(text)
go tool pprof -top -nodecount=20 cpu.pprof > cpu-top.txt
```

## 判讀心法

### CPU profile

**flat vs cum**

- `flat`:函式自己花的時間(不含呼叫的子函式)
- `cum`:累計時間(含子函式)
- 看 flat 找「最耗 CPU 的葉節點」、看 cum 找「整條 path 哪裡最重」

**常見 pattern**

| 看到什麼 | 通常是什麼問題 |
| --- | --- |
| `runtime.mallocgc` 排名很前 | 配置太多、GC 壓力大,看 heap/allocs profile |
| `runtime.gcBgMarkWorker` 高 | GC 在跑,跟上面同源 |
| `runtime.findrunnable` / `runtime.schedule` 高 | goroutine 太多或 syscall 阻塞 |
| `syscall.read` / `Write` 排名很前 | I/O bound 不是 CPU bound,不要在這糾結 |
| 業務函式(自家 package)flat 高 | 真正的熱點,優化目標 |
| 大量時間在 `encoding/json` | 序列化吃重,考慮預先生成 / 換 sonic / 減少欄位 |
| `regexp.*` 排前 | 重複編譯 regex,改用 `MustCompile` 一次到位 |
| `reflect.*` 高 | 反射開銷,看能不能改 code generation |

### Heap profile

兩個重要視角:

- `inuse_space`(預設):當前還活著的物件佔多少
- `alloc_space`(`-alloc_space` flag):從程式開始到現在配置過多少(含已 GC 的)

```bash
go tool pprof -alloc_space heap.pprof
```

**leak 判定**:`inuse_space` 隨時間單調成長、且打到打爆後不回落,基本上就是 leak。在 ramp 結束、流量歸零後再採一次 heap,跟峰值對比,沒回落的部分就是嫌疑。

**配置熱點**:`alloc_space` 排名高但 `inuse_space` 不高 — 不是 leak,是「短命物件配置太頻繁」,GC 跟得上但很累。優化方向是減少配置(sync.Pool / 避免 string-byte 來回轉 / 預先 make 容量足夠的 slice)。

### Goroutine profile

```bash
curl -s http://localhost:6060/debug/pprof/goroutine?debug=2 > goroutine.txt
```

`debug=2` 會給人類可讀的 stack。看兩件事:

1. **總數**:正常服務通常幾百到幾千。如果幾萬甚至幾十萬,可能 goroutine leak。
2. **stack 分布**:大量 goroutine 都停在同一個 stack(例如 `chan receive` 或 `sync.(*WaitGroup).Wait`),代表那邊在堵。

### Block / Mutex

```bash
go tool pprof -top http://localhost:6060/debug/pprof/mutex
go tool pprof -top http://localhost:6060/debug/pprof/block
```

排在前面的就是熱競爭點。常見:

- 全域 map 沒分片,所有讀寫都打同一把鎖 → 改 `sync.Map` 或分片(shard)
- `database/sql` 連線池不夠 → `db.SetMaxOpenConns(...)`
- log 全部 sync 寫同一個 file → 換 buffered logger

## 跟 ramp 壓測搭配的時機

`scripts/ramp_load.go` 在達到「打爆前最後一個穩定階」時自動觸發 30 秒 CPU + heap 採樣,存到 `out/ramp/peak/`。手動也可以在你想看的階段下:

```bash
# 在另一個 terminal,趁壓測還在跑時:
curl -o /tmp/cpu-mid.pprof "http://localhost:6060/debug/pprof/profile?seconds=30"
curl -o /tmp/heap-mid.pprof "http://localhost:6060/debug/pprof/heap"
```

## 比對(diff)

要看「優化前 vs 優化後」差多少,用 `-base`:

```bash
go tool pprof -base before.pprof -top after.pprof
```

差值是負的代表後者比前者少花了那麼多。

## 工具補充

- `pprof -http=:9090 cpu.pprof` 開瀏覽器互動介面(火焰圖、graph、source、disasm 都有)
- `go-torch` 已棄用,直接用 pprof 的 `-svg` 或 `-http` 即可
- `speedscope.app` 可以匯入 pprof,介面更現代
