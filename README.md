# Envoy HTTP JSON Stats Sink (Go Dynamic Module)

A Go implementation of an Envoy stats sink that ships every flush snapshot to
an HTTP endpoint as a JSON POST. Built against the Envoy dynamic modules Go
SDK; compiled as a C-shared library that Envoy loads with `dlopen`.

## What it does

On every `stats_flush_interval`, the module POSTs a JSON payload containing
counters, gauges, text readouts, and (optionally) buffered histogram
observations to a configured URL. It is intended as a starting point /
reference implementation — not a drop-in replacement for StatsD, Prometheus,
or OpenTelemetry sinks.

Payload shape (one object per flush):

```json
{
  "timestamp": "2026-04-29T12:00:00.000Z",
  "labels": {"env": "dev", "service": "envoy-edge"},
  "counters": [{"name": "envoy.http.ingress_http.downstream_rq_total", "value": 42, "delta": 3}],
  "gauges":   [{"name": "envoy.server.memory_allocated", "value": 123456}],
  "text_readouts": [{"name": "envoy.server.version", "value": "..."}],
  "histograms": [{"name": "envoy.http.downstream_rq_time", "value": 12}]
}
```

## Prerequisites

- Go 1.25+ with CGO enabled and a C toolchain
- A local checkout of Envoy that contains the dynamic modules Go SDK; the
  `go.mod` `replace` directive points at
  `/Users/prashanth.chaitanya/git-workspaces/envoy/source/extensions/dynamic_modules`.
  Update that path if your Envoy checkout lives elsewhere.
- An Envoy binary built with the dynamic module stats sink extension enabled
  (it lives under `contrib/stat_sinks/dynamic_modules`)

## Build

Native host build:

```
make build
```

Produces `build/libenvoy_http_stats_sink.so` on Linux and
`build/libenvoy_http_stats_sink.dylib` on macOS.

Cross-build a Linux ELF `.so` from macOS (or any Docker-capable host). The
Envoy dynamic-modules loader hardcodes `.so`, so this is the artifact you
ship to a Linux Envoy:

```
make build-linux                 # defaults to linux/amd64
make build-linux LINUX_ARCH=arm64
```

This bind-mounts the Envoy Go SDK (parsed from the `replace` directive in
`go.mod`) at the same path inside a `golang:1.26-bookworm` container and
produces `build/libenvoy_http_stats_sink.linux.so`.

## Run

In one terminal, start the bundled receiver so you have somewhere to POST to:

```
make run-receiver               # listens on :8080 by default
# or: make run-receiver RECEIVER_ADDR=:9999
```

In a second terminal, start Envoy:

```
export ENVOY_DYNAMIC_MODULES_SEARCH_PATH=$PWD/build
envoy -c envoy.yaml
```

Send some traffic so stats accumulate:

```
curl -s localhost:10000/ -H 'header: foo'
```

Each flush (5s in the sample config) the module POSTs a JSON body to the URL
configured in `sink_config.value.url` — the receiver pretty-prints it to
stdout. If you'd rather ship to something external (httpbin, a real
collector), just change `url` in `envoy.yaml` and skip the receiver.

## Configuration

`sink_config` is passed as `google.protobuf.Struct` and unmarshaled as JSON by
the module. Fields:

| Field                | Type              | Default | Description                                                    |
|----------------------|-------------------|---------|----------------------------------------------------------------|
| `url`                | string            | —       | Required. HTTP endpoint to POST snapshots to.                  |
| `prefix`             | string            | `""`    | Prepended to every metric name.                                |
| `timeout_ms`         | int               | `2000`  | Per-request HTTP timeout.                                      |
| `include_histograms` | bool              | `false` | Buffer `OnHistogramComplete` observations and ship with flush. |
| `labels`             | map<string,string>| `null`  | Top-level labels added to every payload.                       |

## Implementation notes

- **Factory registration**: `init()` calls
  `sdk.RegisterStatSinkConfigFactories` with the `http_json` name. The sample
  YAML selects this factory via `sink_name: http_json`, so a single module
  can expose multiple sink implementations under different names.
- **Threading**: `OnFlush` runs on Envoy's stats flush thread and is
  serialized. `OnHistogramComplete` is called synchronously from whichever
  worker thread recorded the observation, so the histogram buffer is guarded
  by a mutex and uses a short critical section.
- **Backpressure**: an `atomic.Bool` guard drops a flush payload if the
  previous POST is still in flight, rather than fanning out goroutines that
  would queue behind a slow endpoint.
- **Buffer lifetime**: `UnsafeEnvoyBuffer` fields in the snapshot reference
  Envoy-owned memory that is only valid during the `OnFlush` call. The module
  copies every name/value with `ToString()` before handing anything off to
  the goroutine that performs the POST.
- **`do_not_close: true`** is set in the sample bootstrap because Go's
  runtime is not safe to dlclose + re-init within the same process. Leaving
  it unset can crash Envoy on config reload.

## Project layout

```
.
├── Makefile          # `make build` | `make receiver` | `make run-receiver`
├── README.md
├── envoy.yaml        # Sample bootstrap wiring the sink
├── go.mod
├── http_sink.go      # Factory + StatSink implementation
└── receiver/
    └── main.go       # Tiny HTTP server that pretty-prints incoming payloads
```
