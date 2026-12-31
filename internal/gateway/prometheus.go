package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Only a fixed set of aggregate queries can leave the admin API.
func aggregate(ctx context.Context, minutes int) map[string]float64 {
	base := os.Getenv("NF_PROMETHEUS")
	if base == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	interval := fmt.Sprintf("[%dm]", min(minutes, 240))
	sum := func(metric string) string { return "sum(increase(nexusflow_" + metric + interval + "))" }
	lat := "sum by(le)(rate(nexusflow_http_request_duration_seconds_bucket" + interval + "))"
	queries := map[string]string{
		"requests":            sum("http_requests_total"),
		"success":             sum("http_requests_total{status=~\"[23]..\"}"),
		"failed":              sum("http_requests_total{status=~\"[45]..\"}"),
		"limited":             sum("rate_limit_rejected_total"),
		"requests_per_second": "sum(rate(nexusflow_http_requests_total" + interval + "))",
		"average_ms":          "1000*" + sum("http_request_duration_seconds_sum") + "/" + sum("http_request_duration_seconds_count"),
		"cache_hit_percent":   "100*" + sum("cache_hits_total") + "/(" + sum("cache_hits_total") + "+" + sum("cache_misses_total") + ")",
		"transitions":         sum("circuit_transitions_total"),
	}
	for _, p := range []string{"50", "95", "99"} {
		queries["p"+p+"_ms"] = "1000*histogram_quantile(0." + p + "," + lat + ")"
	}
	var parts []string
	for k, q := range queries {
		parts = append(parts, fmt.Sprintf("label_replace((%s),\"measure\",%q,\"\",\".*\")", q, k))
	}
	query := url.Values{"query": {strings.Join(parts, " or ")}, "timeout": {"1500ms"}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/query?"+query.Encode(), nil)
	if e != nil {
		return nil
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil
	}
	var data struct {
		Data struct {
			Result []struct {
				Metric map[string]string
				Value  []any
			}
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&data) != nil {
		return nil
	}
	out := map[string]float64{}
	for _, r := range data.Data.Result {
		if len(r.Value) != 2 {
			continue
		}
		v, e := strconv.ParseFloat(fmt.Sprint(r.Value[1]), 64)
		if e == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			out[r.Metric["measure"]] = v
		}
	}
	return out
}
