package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestQueryPrometheusVectorAndScalar(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("query") == "scalar_expr" {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1700000000,"42.5"]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"a"},"value":[1700000000,"0.91"]},{"metric":{"instance":"b"},"value":[1700000000,"1.2"]}]}}`))
	})
	oldClient := prometheusHTTPClient
	defer func() { prometheusHTTPClient = oldClient }()
	prometheusHTTPClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		rec := newResponseRecorder()
		mux.ServeHTTP(rec, req)
		return &http.Response{StatusCode: rec.status, Header: rec.header, Body: io.NopCloser(strings.NewReader(rec.body.String())), Request: req}, nil
	})}
	t.Setenv("PROMETHEUS_URL", "http://prometheus.test")

	val, found, err := queryPrometheus(context.Background(), "up > 0")
	if err != nil || !found || val != 1.2 {
		t.Fatalf("vector query: val=%v found=%v err=%v", val, found, err)
	}
	val, found, err = queryPrometheus(context.Background(), "scalar_expr")
	if err != nil || !found || val != 42.5 {
		t.Fatalf("scalar query: val=%v found=%v err=%v", val, found, err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type responseRecorder struct {
	status int
	header http.Header
	body   strings.Builder
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{status: http.StatusOK, header: http.Header{}}
}
func (r *responseRecorder) Header() http.Header         { return r.header }
func (r *responseRecorder) WriteHeader(status int)      { r.status = status }
func (r *responseRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

func TestQueryPrometheusNotConfigured(t *testing.T) {
	t.Setenv("PROMETHEUS_URL", "")
	if _, _, err := queryPrometheus(context.Background(), "up"); err == nil {
		t.Fatal("expected error when PROMETHEUS_URL is empty")
	}
}
