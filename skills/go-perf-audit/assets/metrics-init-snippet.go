// metrics-init-snippet.go
//
// 把這個檔案放進使用者專案的 internal/metrics/(或任何合適的 package),
// 並在 main 啟動時 import 一次即可。同時記得在 router 上掛 /metrics 與 pprof handler。
//
// 完整接法看 references/prometheus-metrics.md。

package metrics

import (
	"net/http"
	_ "net/http/pprof" // 啟用 /debug/pprof/* on http.DefaultServeMux

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// HTTPRequestsTotal 是 RED 中的 R 與 E
var HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "http_requests_total",
	Help: "Total number of HTTP requests.",
}, []string{"method", "path", "status"})

// HTTPRequestDuration 是 RED 中的 D
var HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "http_request_duration_seconds",
	Help:    "HTTP request latency.",
	Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
}, []string{"method", "path"})

// HTTPInFlight 反映當下並發處理中的請求數,跟 ramp 壓測的 worker 數對照很有用
var HTTPInFlight = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "http_in_flight_requests",
	Help: "Current number of in-flight HTTP requests.",
})

func init() {
	// 預設 collector 沒裝 runtime/process,自己加上去
	prometheus.MustRegister(collectors.NewGoCollector(
		collectors.WithGoCollections(collectors.GoRuntimeMetricsCollection),
	))
	prometheus.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler 給 /metrics 用
func Handler() http.Handler {
	return promhttp.Handler()
}

// StartPprofServer 在獨立 port 開 pprof,避免暴露在主 service port
// 主 main 啟動時呼叫 go metrics.StartPprofServer(":6060")
func StartPprofServer(addr string) {
	// blank import 已經把 handler 註冊到 DefaultServeMux
	_ = http.ListenAndServe(addr, nil)
}

// 跟你 framework 對接 — 範本(net/http 用法):
//
//   func instrumentHandler(next http.Handler) http.Handler {
//       return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
//           metrics.HTTPInFlight.Inc()
//           defer metrics.HTTPInFlight.Dec()
//
//           rec := &statusRecorder{ResponseWriter: w, status: 200}
//           timer := prometheus.NewTimer(metrics.HTTPRequestDuration.WithLabelValues(r.Method, r.URL.Path))
//           next.ServeHTTP(rec, r)
//           timer.ObserveDuration()
//
//           metrics.HTTPRequestsTotal.WithLabelValues(
//               r.Method, r.URL.Path, strconv.Itoa(rec.status),
//           ).Inc()
//       })
//   }
//
//   gin / echo / fiber 變體看 references/prometheus-metrics.md。
//
// 警告:r.URL.Path 在 cardinality 上很危險(/users/1, /users/2... 都各一個 series)。
// gin 用 c.FullPath()、echo 用 c.Path()、fiber 用 c.Route().Path,可拿到 route pattern。
// 純 net/http 沒有現成 pattern,要自己用 mux 路由的 key 當 label。
