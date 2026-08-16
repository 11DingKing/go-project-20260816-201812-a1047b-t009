# Cold-Chain Freight Dispatch

A self-contained Go backend for a cold-chain freight forwarding scheduling
platform. It coordinates four parties — cargo owners (货主), ship owners (船东),
port dispatchers (港口调度员) and insurance specialists (保险专员) — across four
workflows for the China-Europe Arctic Express route and high-value
temperature-sensitive cargo such as energy storage cabinets and power
batteries:

- **Booking** (订舱): draft → submit → confirm → slot lock → depart.
- **Temperature monitoring** (温控监测): telemetry ingestion, out-of-range
  alarms and data-interruption handling.
- **Insurance** (保险投保): underwriting with a 24-hour pre-sailing rule.
- **Port arrival planning** (到港计划): berth time windows with auto-rescheduling.

## Business rules implemented

1. A confirmed booking must lock its slot within **2 hours**; otherwise the slot
   is released (and a waitlisted booking is promoted).
2. A temperature reading outside **-5 °C … 40 °C** raises an alarm within a
   **10-minute** SLA.
3. An insurance policy must be **effective 24 hours before sailing**; otherwise
   release/departure is frozen.
4. A berth time-window deviation beyond **6 hours** triggers automatic
   rescheduling of all subsequent port-call nodes.
5. Telemetry interruption beyond **30 minutes** routes the batch to manual
   review and records the reason.
6. When several cargo owners contend for the last slots, the waitlist is ordered
   by lock time then credit rating; losing claims fall back to the waitlist.
7. Failed order submission or data upload retains the draft and raw payload and
   auto-retries within **3 minutes**; after exhaustion the responsible
   specialist is notified. Every operation is appended to an auditable trail.

## Configuration

Environment variables (see `config.env`):

| Variable            | Default              | Description                              |
|---------------------|----------------------|------------------------------------------|
| `ADDR`              | `:50405`             | HTTP listen address                      |
| `SNAPSHOT_PATH`     | `./data/state.json`  | JSON state snapshot path (empty = off)   |
| `RETRY_INTERVAL`    | `3m`                 | Retry interval for failed submissions   |
| `RETRY_MAX_ATTEMPTS`| `3`                  | Attempts before specialist notification  |

## Run locally

```bash
go run ./cmd/server
```

The server listens on `:50405` by default. State is snapshotted to
`./data/state.json` and reloaded on restart.

## Docker

Build and run on the default platform:

```bash
docker build -t coldchain-dispatch .
docker run --rm -p 50405:50405 coldchain-dispatch
```

Build for both amd64 and arm64 with buildx:

```bash
docker buildx build --platform linux/amd64,linux/arm64 -t coldchain-dispatch .
```

The final image contains only the runtime binary and `EXPOSE 50405`.

## HTTP API

All request/response bodies are JSON. Mutating endpoints accept an
`Idempotency-Key` header for safe retries.

| Method | Path                                  | Description                              |
|--------|---------------------------------------|------------------------------------------|
| GET    | `/healthz`                            | Liveness probe                           |
| POST   | `/voyages`                            | Create a voyage                          |
| GET    | `/voyages/{id}`                       | Get a voyage                             |
| GET    | `/voyages/{id}/slots`                 | Slot availability/waitlist summary       |
| POST   | `/bookings`                           | Create a booking draft                   |
| GET    | `/bookings/{id}`                      | Get a booking                            |
| POST   | `/bookings/{id}/submit`               | Publish & submit a booking                |
| POST   | `/bookings/{id}/confirm`              | Confirm and reserve a slot               |
| POST   | `/bookings/{id}/lock`                 | Complete the slot lock                   |
| POST   | `/bookings/{id}/cancel`               | Cancel a booking                         |
| POST   | `/bookings/{id}/depart`               | Release for sailing (requires insurance) |
| POST   | `/cargo-batches`                      | Register a cargo batch + monitor         |
| POST   | `/cargo-batches/{id}/readings`       | Ingest a temperature reading             |
| GET    | `/cargo-batches/{id}/monitor`        | Monitor state + readings                 |
| POST   | `/voyages/{id}/insurance`            | Underwrite a policy                      |
| POST   | `/voyages/{id}/insurance/effective`  | Make a policy effective                  |
| GET    | `/voyages/{id}/insurance`            | Get the voyage policy                    |
| POST   | `/voyages/{id}/port-calls`           | Plan a berth node                        |
| POST   | `/port-calls/{id}/berth`             | Record actual berth time                 |
| GET    | `/voyages/{id}/port-calls`           | List the port plan                       |
| GET    | `/audit?type=&id=`                   | Query the audit trail                    |
| GET    | `/notifications?target=`             | List specialist notifications            |
| POST   | `/admin/run-once`                    | Run background workers once              |

Example — create a voyage then a booking:

```bash
curl -s -X POST localhost:50405/voyages \
  -H 'Content-Type: application/json' \
  -d '{"name":"Arctic Express","route":"CN-EU","departure_at":1762500000,"eta":1762665600,"total_slots":3}'

curl -s -X POST localhost:50405/bookings \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: bk-1' \
  -d '{"voyage_id":"<id>","cargo_owner_id":"owner-1","credit_rating":7}'
```

## Architecture

| Package                  | Responsibility                                            |
|--------------------------|-----------------------------------------------------------|
| `internal/domain`        | Entities, state machines and value objects               |
| `internal/store`         | Lock-protected repository with JSON snapshot persistence  |
| `internal/service`       | Workflow orchestration, downstream gateway, retry executor|
| `internal/worker`         | Background tasks (lease, alarm, insurance, retry)         |
| `internal/transport`     | HTTP adapter over the standard-library router            |
| `cmd/server`             | Wiring, graceful shutdown and snapshot loop               |

Concurrency boundary: every mutation runs inside a single store write lock, so
contended slot allocation is resolved serially and deterministically.
Idempotency keys deduplicate submissions; failed operations retain drafts and
raw payloads for replay.

## Testing

```bash
go fmt ./...
go mod tidy
go mod verify
go build ./...
go test -timeout=120s -count=1 ./...
```

Tests use an injected fake clock so time-sensitive rules (2-hour lock, 10-minute
alarm SLA, 30-minute interruption, retry backoff) are verified without sleeping,
and cover normal paths, error paths, state transitions, concurrency/cancellation
and failure recovery.
