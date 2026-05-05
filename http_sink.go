package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/envoyproxy/envoy/source/extensions/dynamic_modules/sdk/go"
	_ "github.com/envoyproxy/envoy/source/extensions/dynamic_modules/sdk/go/abi"
	"github.com/envoyproxy/envoy/source/extensions/dynamic_modules/sdk/go/shared"
)

func init() {
	sdk.RegisterStatSinkConfigFactories(map[string]shared.StatSinkConfigFactory{
		"http_json": &httpJSONFactory{},
	})
}

func main() {}

// httpJSONConfig is the JSON schema we accept via google.protobuf.Struct.
type httpJSONConfig struct {
	// URL to POST each flush snapshot to. Required.
	URL string `json:"url"`
	// Prefix is prepended to every metric name in the payload. Optional.
	Prefix string `json:"prefix"`
	// TimeoutMs is the per-request HTTP timeout. Defaults to 2000 if unset.
	TimeoutMs int `json:"timeout_ms"`
	// IncludeHistograms controls whether OnHistogramComplete observations are
	// buffered and shipped alongside the next flush. Defaults to false.
	IncludeHistograms bool `json:"include_histograms"`
	// ExtraLabels are added to every payload as top-level fields. Optional.
	ExtraLabels map[string]string `json:"labels"`
}

type httpJSONFactory struct{}

func (f *httpJSONFactory) Create(handle shared.StatSinkHandle, config []byte) (shared.StatSink, error) {
	cfg := httpJSONConfig{TimeoutMs: 2000}
	if len(config) > 0 {
		if err := json.Unmarshal(config, &cfg); err != nil {
			return nil, fmt.Errorf("http_json: invalid JSON config: %w", err)
		}
	}
	if cfg.URL == "" {
		return nil, fmt.Errorf("http_json: 'url' is required")
	}

	s := &httpJSONSink{
		cfg:    cfg,
		handle: handle,
		client: &http.Client{Timeout: time.Duration(cfg.TimeoutMs) * time.Millisecond},
	}
	handle.Log(shared.LogLevelInfo, "http_json stats sink initialized: url=%s prefix=%q include_histograms=%t",
		cfg.URL, cfg.Prefix, cfg.IncludeHistograms)
	return s, nil
}

type counterPayload struct {
	Name  string `json:"name"`
	Value uint64 `json:"value"`
	Delta uint64 `json:"delta"`
}

type gaugePayload struct {
	Name  string `json:"name"`
	Value uint64 `json:"value"`
}

type textReadoutPayload struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type histogramObservation struct {
	Name  string `json:"name"`
	Value uint64 `json:"value"`
}

type flushPayload struct {
	Timestamp    string                 `json:"timestamp"`
	Labels       map[string]string      `json:"labels,omitempty"`
	Counters     []counterPayload       `json:"counters"`
	Gauges       []gaugePayload         `json:"gauges"`
	TextReadouts []textReadoutPayload   `json:"text_readouts"`
	Histograms   []histogramObservation `json:"histograms,omitempty"`
}

type httpJSONSink struct {
	shared.EmptyStatSink
	cfg    httpJSONConfig
	handle shared.StatSinkHandle
	client *http.Client

	// histBuf holds observations recorded between flushes when
	// IncludeHistograms is true. Guarded by histMu.
	histMu  sync.Mutex
	histBuf []histogramObservation

	// inflight avoids overlapping POSTs if the endpoint is slow — drop the
	// newer flush rather than piling up goroutines.
	inflight atomic.Bool
}

func (s *httpJSONSink) OnFlush(snapshot shared.MetricSnapshot) {
	payload := flushPayload{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Labels:    s.cfg.ExtraLabels,
	}

	counterCount := snapshot.CounterCount()
	payload.Counters = make([]counterPayload, 0, counterCount)
	for i := uint64(0); i < counterCount; i++ {
		c, ok := snapshot.GetCounter(i)
		if !ok {
			continue
		}
		payload.Counters = append(payload.Counters, counterPayload{
			Name:  s.cfg.Prefix + c.Name.ToString(),
			Value: c.Value,
			Delta: c.Delta,
		})
	}

	gaugeCount := snapshot.GaugeCount()
	payload.Gauges = make([]gaugePayload, 0, gaugeCount)
	for i := uint64(0); i < gaugeCount; i++ {
		g, ok := snapshot.GetGauge(i)
		if !ok {
			continue
		}
		payload.Gauges = append(payload.Gauges, gaugePayload{
			Name:  s.cfg.Prefix + g.Name.ToString(),
			Value: g.Value,
		})
	}

	trCount := snapshot.TextReadoutCount()
	payload.TextReadouts = make([]textReadoutPayload, 0, trCount)
	for i := uint64(0); i < trCount; i++ {
		t, ok := snapshot.GetTextReadout(i)
		if !ok {
			continue
		}
		payload.TextReadouts = append(payload.TextReadouts, textReadoutPayload{
			Name:  s.cfg.Prefix + t.Name.ToString(),
			Value: t.Value.ToString(),
		})
	}

	if s.cfg.IncludeHistograms {
		s.histMu.Lock()
		payload.Histograms = s.histBuf
		s.histBuf = nil
		s.histMu.Unlock()
	}

	body, err := json.Marshal(payload)
	if err != nil {
		s.handle.Log(shared.LogLevelError, "http_json: marshal failed: %v", err)
		return
	}

	if !s.inflight.CompareAndSwap(false, true) {
		s.handle.Log(shared.LogLevelWarn, "http_json: previous POST still in flight, dropping snapshot")
		return
	}
	go s.post(body)
}

func (s *httpJSONSink) post(body []byte) {
	defer s.inflight.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(s.cfg.TimeoutMs)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.URL, bytes.NewReader(body))
	if err != nil {
		s.handle.Log(shared.LogLevelError, "http_json: build request failed: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		s.handle.Log(shared.LogLevelWarn, "http_json: POST to %s failed: %v", s.cfg.URL, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		s.handle.Log(shared.LogLevelWarn, "http_json: POST to %s returned %d", s.cfg.URL, resp.StatusCode)
	}
}

func (s *httpJSONSink) OnHistogramComplete(name shared.UnsafeEnvoyBuffer, value uint64) {
	if !s.cfg.IncludeHistograms {
		return
	}
	// Called synchronously on worker threads — copy the name immediately and
	// append under the lock.
	obs := histogramObservation{Name: s.cfg.Prefix + name.ToString(), Value: value}
	s.histMu.Lock()
	s.histBuf = append(s.histBuf, obs)
	s.histMu.Unlock()
}

func (s *httpJSONSink) OnDestroy() {
	s.handle.Log(shared.LogLevelInfo, "http_json stats sink destroyed")
}
