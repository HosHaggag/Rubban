# Does the `kubectl proxy` hop cost anything?

Rubban reaches every cluster through one `kubectl proxy` per kubeconfig context on loopback (see
`internal/live`). This note records whether talking to the API server directly, with the exec
credential plugin run by Rubban itself, would be faster. The tool is `cmd/benchproxy`:

```bash
go run ./cmd/benchproxy -context <context> [-n 30] [-http2=false] [-direct-first]
```

It starts `kubectl proxy` with Rubban's own arguments, then performs the same reads through the
proxy and directly over HTTPS (cluster CA from the kubeconfig, bearer token from the exec plugin,
connection reuse in both cases). It never writes.

## Measured on 2026-11-10

GKE cluster in me-central2, 290 pods (5.3 MB list), from a WSL2 machine about 85 ms away.
Three runs, 30 requests per path after one warm-up request; p50 and p95 in milliseconds.

| Request | via kubectl proxy | direct, HTTP/1.1 | direct, HTTP/2 |
|---|---|---|---|
| GET /api/v1/pods?limit=500 (5.3 MB) p50 | 177 / 205 / 220 | 145 | 205 / 287 |
| GET /api/v1/pods?limit=500 (5.3 MB) p95 | 252 / 307 / 473 | 189 | 467 / 1081 |
| GET /api/v1/namespaces (21 kB) p50 | 91.5 / 92.3 / 92.3 | 91.8 | 92.7 / 94.3 |
| GET /api/v1/namespaces (21 kB) p95 | 94.9 / 99.1 / 102.2 | 101.7 | 163 / 348 |
| WATCH namespaces, time to first event (p50 of 5) | 92.3 / 92.7 / 96.2 | 690 (one run) | 91.5 / 93.3 |
| kubectl proxy start-up, once per context | 243 / 276 / 474 | – | – |
| kubectl proxy resident memory, per context | 44–47 MB | – | – |

Where a cell has several numbers they are the separate runs.

## Reading

- For ordinary requests the hop is free: a 21 kB GET takes the same 92 ms either way, which is
  the network round trip to the cluster. The proxy keeps one authenticated connection and adds
  no measurable latency to it.
- For a 5 MB list the direct HTTP/1.1 path was about 30 ms (18%) faster in one run, and the direct
  HTTP/2 path was equal or slower, with the worst p95 of all (Go's HTTP/2 client flow-control
  windows are small for large bodies). The spread between runs of the same path is larger than
  the difference between paths.
- Watch set-up is the same through the proxy. The single slow direct watch (690 ms) came from a
  run that opened a new TLS connection per watch; the proxy's connection was already warm.
- The only certain costs of the proxy are its start, a quarter to half a second once per
  cluster, hidden behind the first list, and about 45 MB of memory per open cluster.

## Decision

Keep `kubectl proxy`. A direct transport would need its own kubeconfig parsing, TLS handling and
exec-plugin lifecycle for no latency gain, and would lose the property that any cluster `kubectl`
can reach, Rubban can reach too. Revisit only if memory per open cluster becomes a problem; the
saving is then roughly 45 MB per cluster, not speed.
