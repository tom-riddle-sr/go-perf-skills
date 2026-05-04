# Prometheus client_golang 埋點

## 為何 Prometheus

業界標準、所有 framework 都接得上、`/metrics` 文字格式也方便我們的 ramp 壓測腳本直接 scrape 來算 RED + runtime。

## 安裝

```bash
go get github.com/prometheus/client_golang/prometheus
go get github.com/prometheus/client_golang/prometheus/promhttp
go get github.com/prometheus/client_golang/prometheus/collectors
```

## 要埋什麼

固定埋 4 樣:

1. **HTTP requests total**(counter,標 method/path/status)— Rate / Error rate 都靠這個
2. **HTTP request duration**(histogram,標 method/path)— Duration / P99 / P95
3. **In-flight requests**(gauge)— 看當下有多少 request 在處理中,跟並發直接相關
4. **Go runtime collector** + **Process collector**— GC、heap、goroutine 數、open fd 等(內建 collector,一行接上)

## 共用 metric 定義(放一個檔)

`internal/metrics/metrics.go`(路徑可改):

```go
package metrics

import (
    "github.com/prometheus/client_golang/prometheus"
    "github.com/prometheus/client_golang/prometheus/collectors"
    "github.com/prometheus/client_golang/prometheus/promauto"
)

var (
    HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
        Name: "http_requests_total",
        Help: "Total number of HTTP requests.",
    }, []string{"method", "path", "status"})

    HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
        Name:    "http_request_duration_seconds",
        Help:    "HTTP request latency.",
        Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
    }, []string{"method", "path"})

    HTTPInFlight = promauto.NewGauge(prometheus.GaugeOpts{
        Name: "http_in_flight_requests",
        Help: "Current number of in-flight HTTP requests.",
    })
)

func init() {
    // runtime + process collectors 預設沒裝,自己加
    prometheus.MustRegister(collectors.NewGoCollector(
        collectors.WithGoCollections(collectors.GoRuntimeMetricsCollection),
    ))
    prometheus.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}
```

## 各 framework 接法

### net/http(原生)

```go
import (
    "net/http"
    _ "net/http/pprof"
    "github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
    mux := http.NewServeMux()
    mux.Handle("/metrics", promhttp.Handler())
    mux.Handle("/api/", instrument(apiHandler))
    // pprof 註冊在 DefaultServeMux,自家 mux 要手動接或開另一個 port
    go http.ListenAndServe("localhost:6060", nil)
    http.ListenAndServe(":8080", mux)
}

func instrument(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        metrics.HTTPInFlight.Inc()
        defer metrics.HTTPInFlight.Dec()

        rec := &statusRecorder{ResponseWriter: w, status: 200}
        timer := prometheus.NewTimer(metrics.HTTPRequestDuration.WithLabelValues(r.Method, r.URL.Path))
        next.ServeHTTP(rec, r)
        timer.ObserveDuration()

        metrics.HTTPRequestsTotal.WithLabelValues(
            r.Method, r.URL.Path, strconv.Itoa(rec.status),
        ).Inc()
    })
}

type statusRecorder struct {
    http.ResponseWriter
    status int
}

func (s *statusRecorder) WriteHeader(code int) {
    s.status = code
    s.ResponseWriter.WriteHeader(code)
}
```

### Gin

```go
import (
    "github.com/gin-gonic/gin"
    "github.com/prometheus/client_golang/prometheus/promhttp"
)

func PrometheusMiddleware() gin.HandlerFunc {
    return func(c *gin.Context) {
        metrics.HTTPInFlight.Inc()
        defer metrics.HTTPInFlight.Dec()
        timer := prometheus.NewTimer(metrics.HTTPRequestDuration.WithLabelValues(c.Request.Method, c.FullPath()))
        c.Next()
        timer.ObserveDuration()
        metrics.HTTPRequestsTotal.WithLabelValues(
            c.Request.Method, c.FullPath(), strconv.Itoa(c.Writer.Status()),
        ).Inc()
    }
}

r := gin.New()
r.Use(PrometheusMiddleware())
r.GET("/metrics", gin.WrapH(promhttp.Handler()))
```

注意:用 `c.FullPath()` 不要用 `c.Request.URL.Path`,前者回傳 route pattern(`/users/:id`),後者回實際路徑(`/users/123`),後者會炸 cardinality。

### Echo

```go
import (
    "github.com/labstack/echo/v4"
    "github.com/prometheus/client_golang/prometheus/promhttp"
)

func PrometheusMiddleware() echo.MiddlewareFunc {
    return func(next echo.HandlerFunc) echo.HandlerFunc {
        return func(c echo.Context) error {
            metrics.HTTPInFlight.Inc()
            defer metrics.HTTPInFlight.Dec()
            timer := prometheus.NewTimer(metrics.HTTPRequestDuration.WithLabelValues(c.Request().Method, c.Path()))
            err := next(c)
            timer.ObserveDuration()
            metrics.HTTPRequestsTotal.WithLabelValues(
                c.Request().Method, c.Path(), strconv.Itoa(c.Response().Status),
            ).Inc()
            return err
        }
    }
}

e := echo.New()
e.Use(PrometheusMiddleware())
e.GET("/metrics", echo.WrapHandler(promhttp.Handler()))
```

### Fiber

```go
import (
    "github.com/gofiber/fiber/v2"
    "github.com/gofiber/fiber/v2/middleware/adaptor"
    "github.com/prometheus/client_golang/prometheus/promhttp"
)

func PrometheusMiddleware() fiber.Handler {
    return func(c *fiber.Ctx) error {
        metrics.HTTPInFlight.Inc()
        defer metrics.HTTPInFlight.Dec()
        timer := prometheus.NewTimer(metrics.HTTPRequestDuration.WithLabelValues(c.Method(), c.Route().Path))
        err := c.Next()
        timer.ObserveDuration()
        metrics.HTTPRequestsTotal.WithLabelValues(
            c.Method(), c.Route().Path, strconv.Itoa(c.Response().StatusCode()),
        ).Inc()
        return err
    }
}

app := fiber.New()
app.Use(PrometheusMiddleware())
app.Get("/metrics", adaptor.HTTPHandler(promhttp.Handler()))
```

## ramp 壓測腳本怎麼讀這些 metric

`/metrics` 是 Prometheus 文字格式,長這樣:

```
http_requests_total{method="POST",path="/api/orders",status="200"} 12345
http_request_duration_seconds_bucket{method="POST",path="/api/orders",le="0.1"} 8000
http_request_duration_seconds_bucket{method="POST",path="/api/orders",le="0.25"} 11000
http_request_duration_seconds_count{method="POST",path="/api/orders"} 12345
http_request_duration_seconds_sum{method="POST",path="/api/orders"} 234.5
go_goroutines 245
go_memstats_heap_inuse_bytes 1.2345e+07
```

`scripts/ramp_load.go` 每階結束時 scrape 一次,從前後兩次 snapshot 算:

- **Rate (QPS)** = `Δhttp_requests_total / Δt`
- **Error rate** = `Δrequests(status>=500) / Δhttp_requests_total`
- **P99 latency** = 從 histogram bucket 用線性插值估
- **Goroutines / Heap** = 直接讀 gauge

P99 估法(線性插值):找到第一個 cumulative count ≥ 0.99 × total 的 bucket `le=L_high`,前一個 bucket `le=L_low`,在這兩個 bucket 之間做線性插值。對 SLO 報告夠用,要再準一點得在客戶端記每筆 latency。

## 不要做的事

- **path label 不要放原始 URL**:`/users/123`、`/users/456` 會撐爆 cardinality(每一個 userId 一個 series)。一定用 route pattern。
- **不要在 hot path 用 `WithLabelValues` 多次**:那個函式有點貴。可以快取 observer:`obs := histogram.WithLabelValues("GET", "/api")`,然後重用。
- **Histogram bucket 不要爆多**:預設 11 個 bucket 已經很多。每多一個 bucket × method × path,series 就乘上去。
