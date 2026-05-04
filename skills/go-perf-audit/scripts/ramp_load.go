// ramp_load.go — 漸進式壓測,純 stdlib,目的是找服務的承載邊界並觀察各階指標。
//
// 從 --start 並發開始,每 --interval 加一階(+--step 並發),
// 直到 --max(預設 100000)或達到任一中止條件:
//   - P99 latency > --break-p99-ms
//   - error rate > --break-error-pct
//   - QPS 連續 --break-no-growth-secs 秒不再隨並發成長(飽和)
//
// 每階結束 scrape 一次 --metrics endpoint(Prometheus 文字格式),
// 算 Rate/Error rate/P99,寫進 <out>/stage-<N>.json。
// 第一階跟 peak(打爆前最後穩定階)會觸發 pprof CPU + heap 採樣到 <out>/peak/。
//
// 用法:
//   go run ramp_load.go \
//     --target http://localhost:8080/api/orders \
//     --method POST --body '{"item_id":1}' \
//     --start 100 --step 500 --interval 30s --max 100000 \
//     --break-p99-ms 1000 --break-error-pct 5 \
//     --metrics http://localhost:8080/metrics \
//     --pprof http://localhost:6060 \
//     --out out/ramp/

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ─── Flags ─────────────────────────────────────────────────────────────

type config struct {
	Target            string
	Method            string
	Body              string
	Headers           string
	Start             int
	Step              int
	MaxConc           int
	Interval          time.Duration
	BreakP99Ms        float64
	BreakErrorPct     float64
	BreakNoGrowthSecs int
	Metrics           string
	Pprof             string
	OutDir            string
}

func parseFlags() *config {
	c := &config{}
	flag.StringVar(&c.Target, "target", "", "壓測目標 URL(必填)")
	flag.StringVar(&c.Method, "method", "GET", "HTTP method")
	flag.StringVar(&c.Body, "body", "", "request body")
	flag.StringVar(&c.Headers, "headers", "Content-Type:application/json", "額外 headers,逗號分隔 K:V")
	flag.IntVar(&c.Start, "start", 100, "起步並發")
	flag.IntVar(&c.Step, "step", 500, "每階加多少並發")
	flag.IntVar(&c.MaxConc, "max", 100000, "並發上限")
	flag.DurationVar(&c.Interval, "interval", 30*time.Second, "每階維持時間")
	flag.Float64Var(&c.BreakP99Ms, "break-p99-ms", 1000, "P99 ms 超過就停")
	flag.Float64Var(&c.BreakErrorPct, "break-error-pct", 5, "錯誤率 % 超過就停")
	flag.IntVar(&c.BreakNoGrowthSecs, "break-no-growth-secs", 30, "QPS 連續 N 秒不成長就停")
	flag.StringVar(&c.Metrics, "metrics", "", "Prometheus /metrics URL(必填)")
	flag.StringVar(&c.Pprof, "pprof", "", "pprof base URL(例 http://host:6060),空=不採 pprof")
	flag.StringVar(&c.OutDir, "out", "out/ramp", "輸出目錄")
	flag.Parse()

	if c.Target == "" || c.Metrics == "" {
		flag.Usage()
		log.Fatal("--target 與 --metrics 都是必填")
	}
	return c
}

// ─── Worker pool ───────────────────────────────────────────────────────

type pool struct {
	cfg     *config
	hdrs    http.Header
	bodyBuf []byte

	wantConc atomic.Int64 // 期望並發數
	curConc  atomic.Int64 // 當前實際 worker 數
	stopAll  chan struct{}
	wg       sync.WaitGroup
}

func newPool(cfg *config) *pool {
	p := &pool{
		cfg:     cfg,
		hdrs:    http.Header{},
		bodyBuf: []byte(cfg.Body),
		stopAll: make(chan struct{}),
	}
	for _, kv := range strings.Split(cfg.Headers, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		i := strings.IndexByte(kv, ':')
		if i < 0 {
			continue
		}
		p.hdrs.Set(strings.TrimSpace(kv[:i]), strings.TrimSpace(kv[i+1:]))
	}
	return p
}

// scaleTo 把當前 worker 數調整到 target(只加,不減 — ramp 永遠單調上升)
func (p *pool) scaleTo(target int) {
	p.wantConc.Store(int64(target))
	for int(p.curConc.Load()) < target {
		p.curConc.Add(1)
		p.wg.Add(1)
		go p.run()
	}
}

func (p *pool) run() {
	defer p.wg.Done()

	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 100,
			IdleConnTimeout:     90 * time.Second,
		},
	}

	for {
		select {
		case <-p.stopAll:
			return
		default:
		}

		// 動態縮減:若期望並發比目前少,自己退出
		if p.curConc.Load() > p.wantConc.Load() {
			p.curConc.Add(-1)
			return
		}

		var body io.Reader
		if len(p.bodyBuf) > 0 {
			body = bytes.NewReader(p.bodyBuf)
		}
		req, err := http.NewRequest(p.cfg.Method, p.cfg.Target, body)
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		req.Header = p.hdrs.Clone()

		resp, err := client.Do(req)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
}

func (p *pool) stop() {
	close(p.stopAll)
	p.wg.Wait()
}

// ─── Prometheus /metrics scrape ────────────────────────────────────────

type metricsSnapshot struct {
	Timestamp        time.Time          `json:"timestamp"`
	HTTPRequestTotal map[string]float64 `json:"http_request_total"` // status -> count
	DurationBuckets  map[float64]float64 `json:"duration_buckets"`  // le -> cumulative count
	DurationCount    float64            `json:"duration_count"`
	DurationSum      float64            `json:"duration_sum"`
	InFlight         float64            `json:"in_flight"`
	Goroutines       float64            `json:"goroutines"`
	HeapInUseMB      float64            `json:"heap_inuse_mb"`
	GCPauseSecs      float64            `json:"gc_pause_secs_total"`
	OpenFDs          float64            `json:"open_fds"`
}

func scrapeMetrics(url string) (*metricsSnapshot, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	s := &metricsSnapshot{
		Timestamp:        time.Now(),
		HTTPRequestTotal: map[string]float64{},
		DurationBuckets:  map[float64]float64{},
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, val, ok := parseMetricLine(line)
		if !ok {
			continue
		}

		switch name {
		case "http_requests_total":
			s.HTTPRequestTotal[labels["status"]] += val
		case "http_request_duration_seconds_bucket":
			le := labels["le"]
			f, err := strconv.ParseFloat(le, 64)
			if err != nil {
				continue
			}
			s.DurationBuckets[f] += val
		case "http_request_duration_seconds_count":
			s.DurationCount += val
		case "http_request_duration_seconds_sum":
			s.DurationSum += val
		case "http_in_flight_requests":
			s.InFlight = val
		case "go_goroutines":
			s.Goroutines = val
		case "go_memstats_heap_inuse_bytes":
			s.HeapInUseMB = val / 1024 / 1024
		case "go_gc_duration_seconds_sum":
			s.GCPauseSecs = val
		case "process_open_fds":
			s.OpenFDs = val
		}
	}
	return s, nil
}

// parseMetricLine 解 `name{k="v",...} 1.23` 或 `name 1.23`
func parseMetricLine(line string) (name string, labels map[string]string, val float64, ok bool) {
	labels = map[string]string{}
	sp := strings.LastIndexByte(line, ' ')
	if sp < 0 {
		return
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(line[sp+1:]), 64)
	if err != nil {
		return
	}
	val = v
	head := line[:sp]
	if i := strings.IndexByte(head, '{'); i >= 0 {
		name = head[:i]
		ls := strings.TrimSuffix(head[i+1:], "}")
		for _, kv := range splitLabels(ls) {
			eq := strings.IndexByte(kv, '=')
			if eq < 0 {
				continue
			}
			k := strings.TrimSpace(kv[:eq])
			v := strings.Trim(strings.TrimSpace(kv[eq+1:]), `"`)
			labels[k] = v
		}
	} else {
		name = head
	}
	ok = true
	return
}

func splitLabels(s string) []string {
	// 簡易處理,不處理含逗號的 label value(本 skill 場景用不到)
	return strings.Split(s, ",")
}

// ─── Stage 計算 ────────────────────────────────────────────────────────

type stageResult struct {
	Stage      int     `json:"stage"`
	Concurrency int     `json:"concurrency"`
	DurationS  float64 `json:"duration_s"`
	QPS        float64 `json:"qps"`
	ErrorPct   float64 `json:"error_pct"`
	P50Ms      float64 `json:"p50_ms"`
	P95Ms      float64 `json:"p95_ms"`
	P99Ms      float64 `json:"p99_ms"`
	MeanMs     float64 `json:"mean_ms"`
	InFlight   float64 `json:"in_flight"`
	Goroutines float64 `json:"goroutines"`
	HeapMB     float64 `json:"heap_mb"`
	GCPauseS   float64 `json:"gc_pause_s"`
	OpenFDs    float64 `json:"open_fds"`
}

func computeStage(stage, conc int, before, after *metricsSnapshot) stageResult {
	dt := after.Timestamp.Sub(before.Timestamp).Seconds()
	if dt <= 0 {
		dt = 1
	}

	var totalBefore, totalAfter, errBefore, errAfter float64
	for s, v := range before.HTTPRequestTotal {
		totalBefore += v
		if isErrorStatus(s) {
			errBefore += v
		}
	}
	for s, v := range after.HTTPRequestTotal {
		totalAfter += v
		if isErrorStatus(s) {
			errAfter += v
		}
	}
	dReq := totalAfter - totalBefore
	dErr := errAfter - errBefore
	qps := dReq / dt
	errPct := 0.0
	if dReq > 0 {
		errPct = dErr / dReq * 100
	}

	dCount := after.DurationCount - before.DurationCount
	dSum := after.DurationSum - before.DurationSum
	mean := 0.0
	if dCount > 0 {
		mean = dSum / dCount * 1000
	}

	return stageResult{
		Stage:       stage,
		Concurrency: conc,
		DurationS:   dt,
		QPS:         qps,
		ErrorPct:    errPct,
		P50Ms:       histPercentile(before, after, 0.50),
		P95Ms:       histPercentile(before, after, 0.95),
		P99Ms:       histPercentile(before, after, 0.99),
		MeanMs:      mean,
		InFlight:    after.InFlight,
		Goroutines:  after.Goroutines,
		HeapMB:      after.HeapInUseMB,
		GCPauseS:    after.GCPauseSecs - before.GCPauseSecs,
		OpenFDs:     after.OpenFDs,
	}
}

func isErrorStatus(s string) bool {
	return len(s) >= 1 && (s[0] == '5' || s == "")
}

// histPercentile 用兩個 snapshot 的差值估 percentile(線性插值)
func histPercentile(before, after *metricsSnapshot, q float64) float64 {
	type pair struct {
		le    float64
		count float64
	}
	var diffs []pair
	for le, a := range after.DurationBuckets {
		b := before.DurationBuckets[le]
		diffs = append(diffs, pair{le, a - b})
	}
	if len(diffs) == 0 {
		return 0
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].le < diffs[j].le })
	total := diffs[len(diffs)-1].count
	if total <= 0 {
		return 0
	}
	target := q * total
	for i, d := range diffs {
		if d.count >= target {
			leLow := 0.0
			cLow := 0.0
			if i > 0 {
				leLow = diffs[i-1].le
				cLow = diffs[i-1].count
			}
			leHigh := d.le
			cHigh := d.count
			if cHigh == cLow {
				return leHigh * 1000
			}
			return (leLow + (leHigh-leLow)*((target-cLow)/(cHigh-cLow))) * 1000
		}
	}
	return diffs[len(diffs)-1].le * 1000
}

// ─── pprof 採樣 ────────────────────────────────────────────────────────

func capturePprof(pprofURL, outDir string) {
	if pprofURL == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		log.Printf("mkdir %s: %v", outDir, err)
		return
	}
	log.Printf("→ 觸發 pprof 採樣到 %s(30 秒)", outDir)

	var wg sync.WaitGroup
	get := func(url, dst string) {
		defer wg.Done()
		resp, err := http.Get(url)
		if err != nil {
			log.Printf("pprof %s: %v", url, err)
			return
		}
		defer resp.Body.Close()
		f, err := os.Create(dst)
		if err != nil {
			log.Printf("create %s: %v", dst, err)
			return
		}
		defer f.Close()
		io.Copy(f, resp.Body)
	}

	wg.Add(1)
	go get(pprofURL+"/debug/pprof/profile?seconds=30", filepath.Join(outDir, "cpu.pprof"))
	wg.Add(1)
	go get(pprofURL+"/debug/pprof/heap", filepath.Join(outDir, "heap.pprof"))
	wg.Add(1)
	go get(pprofURL+"/debug/pprof/goroutine?debug=2", filepath.Join(outDir, "goroutine.txt"))
	wg.Add(1)
	go get(pprofURL+"/debug/pprof/allocs", filepath.Join(outDir, "allocs.pprof"))
	wg.Wait()
	log.Printf("✓ pprof 採樣完成")
}

// ─── 主流程 ────────────────────────────────────────────────────────────

func main() {
	cfg := parseFlags()
	if err := os.MkdirAll(cfg.OutDir, 0755); err != nil {
		log.Fatal(err)
	}

	log.Printf("ramp 開始:%s, %d → %d step %d / %v", cfg.Target, cfg.Start, cfg.MaxConc, cfg.Step, cfg.Interval)
	p := newPool(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stages := []stageResult{}
	conc := cfg.Start
	stage := 0
	prevQPS := 0.0
	noGrowthMs := 0
	var lastStable *stageResult
	breakReason := ""

	for {
		stage++
		log.Printf("[stage %d] 並發 = %d", stage, conc)
		p.scaleTo(conc)

		before, err := scrapeMetrics(cfg.Metrics)
		if err != nil {
			log.Fatalf("scrape /metrics: %v", err)
		}

		// stage-1 一開始就採一次 pprof(low load 樣本)
		if stage == 1 && cfg.Pprof != "" {
			go capturePprof(cfg.Pprof, filepath.Join(cfg.OutDir, "stage-1-pprof"))
		}

		select {
		case <-time.After(cfg.Interval):
		case <-ctx.Done():
		}

		after, err := scrapeMetrics(cfg.Metrics)
		if err != nil {
			log.Fatalf("scrape /metrics: %v", err)
		}

		s := computeStage(stage, conc, before, after)
		stages = append(stages, s)
		log.Printf("  QPS=%.0f err=%.2f%% P50=%.0fms P99=%.0fms goroutines=%.0f heap=%.0fMB",
			s.QPS, s.ErrorPct, s.P50Ms, s.P99Ms, s.Goroutines, s.HeapMB)
		writeJSON(filepath.Join(cfg.OutDir, fmt.Sprintf("stage-%d.json", stage)), s)

		// 中止條件
		if s.P99Ms > cfg.BreakP99Ms {
			breakReason = fmt.Sprintf("P99 %.0fms > %vms", s.P99Ms, cfg.BreakP99Ms)
			break
		}
		if s.ErrorPct > cfg.BreakErrorPct {
			breakReason = fmt.Sprintf("error %.2f%% > %v%%", s.ErrorPct, cfg.BreakErrorPct)
			break
		}
		// QPS 不再隨並發成長
		if s.QPS-prevQPS < float64(cfg.Step)*0.05 { // 不到 step × 5% 就算沒長
			noGrowthMs += int(cfg.Interval / time.Second)
			if noGrowthMs >= cfg.BreakNoGrowthSecs {
				breakReason = fmt.Sprintf("QPS 飽和(連續 %ds 無成長)", noGrowthMs)
				break
			}
		} else {
			noGrowthMs = 0
		}
		// 此階為穩定階,記下作為 peak 候選
		stable := s
		lastStable = &stable
		prevQPS = s.QPS

		// 進下一階
		if conc >= cfg.MaxConc {
			breakReason = fmt.Sprintf("已達並發上限 %d 仍未打爆", cfg.MaxConc)
			break
		}
		conc += cfg.Step
		if conc > cfg.MaxConc {
			conc = cfg.MaxConc
		}
	}

	// peak 採 pprof(同步等完)
	if lastStable != nil && cfg.Pprof != "" {
		// 為了採到 peak,先把並發回到 lastStable 再採
		p.scaleTo(lastStable.Concurrency)
		time.Sleep(2 * time.Second)
		capturePprof(cfg.Pprof, filepath.Join(cfg.OutDir, "peak"))
	}

	p.stop()

	summary := map[string]any{
		"break_reason": breakReason,
		"stages":       stages,
	}
	if lastStable != nil {
		summary["peak_stage"] = lastStable.Stage
		summary["peak_concurrency"] = lastStable.Concurrency
		summary["peak_qps"] = lastStable.QPS
	}
	writeJSON(filepath.Join(cfg.OutDir, "summary.json"), summary)
	log.Printf("✓ ramp 結束。原因:%s", breakReason)
	log.Printf("  summary: %s", filepath.Join(cfg.OutDir, "summary.json"))
}

func writeJSON(path string, v any) {
	f, err := os.Create(path)
	if err != nil {
		log.Printf("create %s: %v", path, err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
