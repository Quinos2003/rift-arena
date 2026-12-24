# Rift Arena

An original 2D top-down team shooter for the browser. Two teams (3v3 up to 8v8) fight in a walled arena for about ten minutes per ranked match. Every player is a coloured circle with an aim line; walls are rectangles. The game is small on purpose: the project exists to build a production-shaped multiplayer netcode stack end to end.

Original IP. No names, maps, characters or art from existing games.

## Concept

- **Genre:** top-down arena shooter, hitscan weapons, short respawns.
- **Match:** two teams, first to the kill target or the higher score when the 10 minute clock runs out.
- **Ranked:** Glicko-2 ratings, matchmaking by rating with a widening search window.
- **Platform:** browser client (TypeScript, Canvas 2D), Go game server.

## Gameplay

| Rule | Value |
|---|---|
| Team size | 3v3 to 8v8 (dev mode allows 1v1) |
| Match length | 10 minutes (36,000 ticks at 60 Hz) |
| Win condition | First team to 50 kills, else most kills at time-out, else draw |
| Player | Circle, radius 20 px, 100 HP |
| Movement | 8-directional, 4 px per tick (240 px/s), diagonals scaled by 181/256 |
| Rifle (1) | 20 damage, range 900 px, 8 tick cooldown (7.5 shots/s) |
| Scattergun (2) | 5 pellets x 12 damage, range 420 px, about 4 degrees between pellets, 40 tick cooldown |
| Lance (3) | 70 damage, range 1600 px, 70 tick cooldown |
| Weapon switch | 12 ticks before the next shot; selection rides in input bits 5-6 and is resent every tick, so a lost packet cannot drop it |
| Respawn | 180 ticks (3 s) at a team spawn point |
| Maps | 2000 x 1200 px, axis-aligned rectangular walls, mirror-symmetric: `foundry`, `canyon`, `twin-gates`; ranked matches rotate through them (`-arena rotation`) |

Controls: WASD to move, mouse to aim, left click to fire, 1-3 to switch weapon.

## Netcode design

The server is the only authority. Clients send inputs, never positions or hit claims.

### Tick

- Fixed simulation step of 60 Hz (`TickRate = 60`, 16.67 ms). The tick counter is a `uint32` and is the only clock the protocol uses.
- Movement and collision use **integer fixed-point** coordinates: 1 px = 16 sub-units. The same integer code runs on the server (Go) and in client prediction (TypeScript), so a predicted position equals the authoritative one bit for bit. A cross-language golden-vector test enforces this.
- Only the server computes hits. Hit tests use `float64` but run only on the server and in replays of the same binary, so they stay deterministic.

### Input

Each client step (60 Hz, accumulator driven) samples one input:

```
Input { seq u32, buttons u8 (up, down, left, right, fire), aim u16 (angle * 65536 / 2pi), viewTick u32, viewFrac u8 }
```

- `seq` increases by one per client step.
- The client sends every unacknowledged input (up to 32) in each packet, so a dropped packet is repaired by the next one.
- The server keeps a per-player input queue and applies **each input exactly once, in `seq` order, as one movement step**. If a player's queue is empty in a tick, that player does not move; the client never predicted that step either, so prediction stays exact. If the queue backs up (burst after a stall) the server drains up to 2 inputs per tick; the queue is capped at 32 to bound speed-hack gain.
- `viewTick` + `viewFrac/256` is the server time of the world the player was looking at when they pressed fire. It drives lag compensation.

### Snapshots, deltas and acks

- The server builds one world snapshot per tick and keeps the last 64 in a ring.
- It sends snapshots at 30 Hz (every 2nd tick, configurable).
- Every client packet carries `ackTick`, the newest snapshot tick the client has fully decoded.
- Each outgoing snapshot is encoded as a **delta against the client's acked snapshot** if that snapshot is still in the server ring; otherwise it is sent in full (`baseTick = 0`).
- Delta encoding per entity: a 1-byte field mask (position, aim, hp, flags, kills/deaths), then only the changed fields as zig-zag varints of the difference. Entities absent in the base are sent in full; entities gone from the current snapshot are listed as removed.
- Each snapshot also carries the receiving player's `lastInputSeq` (the last input the server applied for them) and the events since the last send (shots with start/end/hit, kills).
- The client keeps its own ring of decoded snapshots so it can resolve any `baseTick` the server picks. A round-trip test proves `Decode(Encode(cur, base), base) == cur`.

### Client prediction and reconciliation

1. Client applies its own input immediately with the shared movement code and stores it in a pending list.
2. On each snapshot, it takes the authoritative state of its own player, drops pending inputs with `seq <= lastInputSeq`, resets to the server state, and re-applies the remaining pending inputs.
3. Any resulting position error is blended out over a few frames for rendering only; the simulation state jumps to the corrected value.

### Entity interpolation

Remote players are rendered 100 ms (6 ticks, about 3 snapshots at 30 Hz) behind the newest snapshot. The client interpolates linearly between the two snapshots that bracket render time. Interpolation delay adapts to observed snapshot jitter between 4 and 12 ticks (67 to 200 ms). The render time is what the client reports as `viewTick/viewFrac`.

### Lag-compensated hit detection (rewind)

- The server keeps per-tick position history for every player for the last 1 second (60 ticks).
- When it applies an input with the fire bit, it clamps the input's view time to `[now - 30 ticks, now]` (500 ms max rewind) and reconstructs every other player's position at that time by interpolating between the two stored ticks.
- The ray starts at the shooter's current authoritative position and runs along the input's aim angle. The closest wall or rewound player circle along the ray wins.
- Damage applies to the present-time victim. Walls are static, so they need no rewind.
- The cap keeps high-ping players from shooting people who have been behind cover for a long time ("shot around the corner" bounded to 500 ms).

### Protocol

Binary, little endian, varints where noted. First byte is the message type.

| Type | Dir | Body |
|---|---|---|
| `0x01 Hello` | C to S | protocol version u8, name (len-prefixed UTF-8), account id, secret (both empty to register) |
| `0x02 Welcome` | S to C | player id u16, team u8, current tick, tick rate, snapshot rate, map walls, roster, next input seq u32 |
| `0x03 Input` | C to S | ackTick u32, first seq u32, count u8, inputs |
| `0x04 Snapshot` | S to C | tick u32, baseTick u32, lastInputSeq u32, match state, entity delta, events |
| `0x05 Queue` | S to C | queue status (position, players waiting, search window) |
| `0x06 MatchEnd` | S to C | winner, scores, rating changes |
| `0x07 Ping` / `0x08 Pong` | both | client timestamp, for RTT |
| `0x09 Account` | S to C | account id, secret (only on registration), rating, RD, games |
| `0x0A Reject` | S to C | code u8, retry-after seconds u32; the server closes right after |
| `0x0B Spectate` | C to S | protocol version u8, match id (empty = newest live match); replaces Hello |

Version mismatch closes the connection.

### Accounts

The first Hello carries no account. The server registers one and replies with an `Account` message holding the account id and a random 256-bit secret, which the client stores (per `?profile=`). The server keeps only `sha256(secret)` and compares in constant time; an unknown id costs the same work as a wrong secret and returns the same error. Later Hellos send the id and secret.

- Registration is limited per peer address (3 at once, then one per 20 minutes) and by a total account cap; limiter memory is bounded.
- Failures reach the client as a bare `Reject` code (version, auth, rate limited, full, internal) with an optional retry-after; the client maps codes to fixed text. Internal error text and secrets are never sent or logged.
- Account updates are optimistic: every row carries a version, `Update` only succeeds against the version that was read, and callers re-read and retry on conflict.

### Reconnects and dodging

- A player whose connection drops keeps their seat. Sending Hello again with the same account while the match runs routes the new connection into the seat: the room resends Welcome with `NextSeq` (the input seq to continue from), resets the snapshot ack so the next snapshot is full, and the client resumes prediction from there. The browser client retries automatically up to five times.
- A match only ends early when nobody has been connected for the reconnect grace (20 s).
- Leaving is a dodge. In a completed match a player who is gone at the end is rated as a loss even if their team won, gets `Dodges++` and a matchmaking lockout of 1, 2, 4, 8, then 15 minutes (`Reject` code 6 with retry-after). A match abandoned by everyone is not rated at all; each leaver only gets the dodge penalty. Server shutdown changes nothing.

### Spectators

- A connection that opens with `Spectate` instead of `Hello` watches a live match; no account is needed. The lobby picks the named match or the newest one, else replies `Reject` code 7 (no match).
- The room shows spectators the match 3 s (180 ticks) behind real time, so a second tab cannot be used to see enemies live. Welcome carries player id 0.
- Spectators get the same delta snapshots and events as players and ack them through `Input` messages; the inputs in those messages are ignored, so a watcher cannot steer anyone. An ack for a tick that was not sent yet is ignored.
- At most 8 spectators per room (`Reject` code 4 beyond that). At match end the pending frames are flushed, then `MatchEnd` (no rating fields) and close. In the browser client, press Watch (or open `?match=ID`).

### Replay viewer

- Every finished match is stored as its input log. The browser viewer does not simulate: `GET /api/replays/{id}` re-runs the log on the server and returns a replay stream, `RIFTRPL1`, then the spectator Welcome (arena, roster), then one snapshot message per 2 ticks with the events since the previous frame, each a delta against the frame before. The client decodes it with the live snapshot decoder, so the viewer shares the netcode path and the cross-language golden test covers it.
- `GET /api/replays` lists the 20 newest matches this build can replay (older `ReplayVersion` logs are skipped).
- Rendering is bounded: 2 concurrent renders (503 with `Retry-After` beyond that), 8 rendered streams cached, ids validated before the store is touched, fixed error text. A 26 s 1v1 match is 19 KB, 6 KB gzipped.
- Controls: space play/pause, arrows seek 5 s, `-`/`+` speed (0.25x to 4x), click the bar to seek, Esc to leave. `?replay=ID` opens one directly.

### Transport

`ports.Transport` / `ports.Conn` is a message-oriented interface (`Send([]byte)`, `Recv() <-chan []byte`, `Close()`). The protocol assumes an **unreliable, unordered** channel (sequence numbers, acks, redundant inputs, full snapshot fallback), so it works unchanged over:

1. WebSocket (browser; reliable, so loss shows up as latency instead),
2. raw UDP for native clients and bots (`-udp-addr`, shipped),
3. WebTransport datagrams for browsers (planned; needs HTTP/3 and a certificate the browser pins by hash).

UDP framing: every client datagram starts with a 16-byte cookie, `HMAC-SHA256(server key, 30 s epoch || peer address)` truncated. A datagram without a valid cookie gets only a 17-byte challenge (`0xFF || cookie`), never game data, and datagrams too small to carry a payload get nothing, so a spoofed source can neither open a session nor be used for amplification. Sessions are capped, rate-limited per peer and closed after 15 s of silence. Server datagrams are bare protocol messages.

Because datagrams can be lost, the protocol repeats what must arrive: clients re-send Hello until the `Account` reply arrives (the lobby repeats that reply, secret included, on a duplicate Hello), the room repeats `Welcome` every 30 ticks until the client speaks, and `MatchEnd` is sent three times. Inputs are already redundant and snapshots fall back to full when a base is missing.

### Network conditioner

A `Conn` decorator that adds latency, jitter and packet loss (and drops out-of-order delivery when configured). Used by tests and selectable from the server CLI for manual play testing.

## Invariants

1. The server never trusts client positions, health, hits or timestamps beyond the bounded view time.
2. Each input is applied at most once and in `seq` order.
3. Movement is pure integer math and identical in Go and TypeScript.
4. `World.Step` is a pure function of the previous world and the inputs of that tick. No wall clock, no map iteration order, no unseeded randomness.
5. Replaying a match's input log from its seed reproduces the same state hash at every checkpoint.
6. A delta snapshot is only encoded against a base the client has acked.
7. Rewind never exceeds 30 ticks.
8. `internal/core` imports only the standard library and other `internal/core` packages (enforced by an architecture test).

## Architecture

Go server, hexagonal:

```
server/
  cmd/riftd/                 composition root: flags, wiring, HTTP server, `verify` command
  internal/core/
    domain/                  world, movement, collision, hitscan, rewind history,
                             snapshot model, glicko2, replay log, seeded RNG
    domain/wire/             binary protocol and delta snapshot codec
    ports/                   Transport, Conn, AccountStore, ReplayStore, Clock, Entropy
    service/
      game/                  room: tick loop, input queues, acks, delta snapshots, replay recording, delayed spectators
      lobby/                 handshake, queue loop, match lifecycle, rating + replay persistence
      matchmaking/           rating-window queue, snake-draft balancing, team Glicko-2 updates
      replay/                replay runner and hash-checkpoint verifier
      replayview/            renders stored replays to delta-snapshot streams (bounded cache and renders)
      accounts/              registration, secret check, per-address limits
      metrics/               tick-time histogram and bandwidth counters
      predict/               reference client: prediction, reconciliation, interpolation
  internal/adapters/
    inbound/ws/              WebSocket transport (flushes on close)
    inbound/replayhttp/      GET /api/replays and /api/replays/{id}
    inbound/udp/             cookie-gated UDP transport and dialling client
    inbound/multi/           merges transports so WebSocket and UDP share one lobby
    inbound/memnet/          in-memory transport for tests and bots
    inbound/netcond/         latency / jitter / loss conditioner (Conn and Transport decorators)
    outbound/memstore/       in-memory account store
    outbound/pgstore/        Postgres account store (pgx, embedded schema)
    outbound/filereplay/     JSON replay files on disk
    outbound/sysclock/       wall clock
  internal/archtest/         enforces the layering rules below
  internal/integration/      end-to-end tests: room + codec + reference client over the conditioner
client/                      Vite + TypeScript + Canvas 2D
  src/sim.ts                 integer movement + collision (mirror of Go, golden-tested)
  src/protocol.ts            codec (mirror of Go, golden-tested against Go bytes)
  src/predict.ts             prediction, reconciliation, adaptive interpolation
  src/replay.ts              replay player: frames, speed, pause, seek
  src/main.ts                input, fixed-step loop, render, HUD
  scripts/smoke.ts           headless two-bot smoke test over a real WebSocket
```

Layering (checked by `internal/archtest`): `domain` imports only the standard library and itself; `ports` adds `domain`; `service` adds `ports`. Core never imports `net`, `os`, `database/sql` or `math/rand`.

## Load test

`go run ./cmd/riftload -rooms 60 -players 16 -seconds 10` runs full 8v8 rooms of bots in one process (in-memory pipes, real 60 Hz) and reports from the same recorder riftd serves at `/debug/metrics`. Bots predict, interpolate and fire at the nearest visible enemy.

Measured on a 12-core laptop (Apple silicon), 60 rooms x 16 bots, 10 s:

| Metric | Value |
|---|---|
| Ticks | 3,594/s (60 rooms at 60 Hz) |
| Tick time | mean 39 us, p50 <= 100 us, p99 <= 250 us, max 14 ms (one GC/scheduler outlier) against a 16.7 ms budget |
| Snapshot bandwidth | 4.4 KB/s per player, 152 B per snapshot on average |
| One 8v8 tick (`BenchmarkRoomTick16`) | about 16 us, 235 allocations |

At 4.4 KB/s per player an 8v8 match sends about 0.25 GB per hour, under the 0.35 GB/h assumed in the cost estimate below.

## Phases

1. **Spec + repo** (this README).
2. **Core sim:** fixed-point movement, collision, hitscan, deterministic step, state hash.
3. **Netcode:** wire protocol, snapshot delta + acks, input queues, rewind.
4. **Transport:** WebSocket adapter, in-memory transport, network conditioner.
5. **Client:** prediction, reconciliation, interpolation, rendering. Playable in two tabs.
6. **Ranked:** Glicko-2, matchmaking queue, team balancing.
7. **Replays:** input log recording, deterministic replay verification.
8. **Transport v2:** WebTransport datagrams and UDP.
9. **Hosting:** Fly.io Mumbai, metrics, load test with bots.
10. **Polish:** more maps and weapons, live spectators, replay viewer (done).

## Hosting (Fly.io, Mumbai `bom`)

Config only: `Dockerfile` and `fly.toml` are in the repo, nothing deploys automatically.

- **Image.** A multi-stage `Dockerfile` runs the client tests and build, builds a static `riftd`, and ships both on distroless (about 20 MB). The default target runs as a non-root user. `docker build -t rift-arena . && docker run --rm -p 127.0.0.1:8080:8080 rift-arena` serves the game on localhost. Inside the container riftd listens on all interfaces (it defaults to 127.0.0.1 elsewhere); metrics stay on 9091, which is not published.
- **One machine.** Rooms are in memory, so `fly.toml` runs one always-on machine (`auto_stop_machines = "off"`, `fly scale count 1`). Accounts persist in Postgres when the `RIFT_PG_DSN` secret is set; replays go to the `rift_data` volume at `/data`.
- **HTTP.** WebSocket, the static client and the replay API go through the Fly proxy on 443, with a `/healthz` check.
- **UDP.** Fly needs three things for game datagrams:
  - a dedicated IPv4 (`fly ips allocate-v4`, billed monthly; UDP does not work on IPv6 or the shared IPv4);
  - a `protocol = "udp"` service;
  - the server binding `fly-global-services:7777`, so replies leave from the public address. `fly.toml` passes `-udp-addr fly-global-services:7777`.
- **Root on Fly.** Fly mounts volumes owned by root, so the `fly` build target runs as root. Each Fly Machine is its own Firecracker microVM.
- **WebTransport.** Not implemented. It would need QUIC on UDP 443 with our own TLS certificate, because the Fly proxy does not terminate QUIC.
- **Manual steps.** The comment at the top of `fly.toml` lists them: create the app, volume and IPv4, set secrets, deploy.

### Rough cost (INR, assume ₹86 per USD; check current Fly pricing before relying on it)

| Item | Spec | Approx / month |
|---|---|---|
| Game server | shared-cpu-2x, 1 GB, always on | ₹950 |
| Dedicated IPv4 (needed for UDP) | 1 | ₹170 |
| Volume for replays / ratings | 3 GB | ₹40 |
| Egress (India region priced higher than NA/EU) | see below | usage |

Egress estimate: an 8v8 match is 16 players at 30 snapshots/s at a conservative 200 bytes each (measured: 254 B full, about 50 B delta for 16 moving players), around 96 KB/s or 0.35 GB per match-hour. At roughly $0.12/GB that is about ₹3.6 per match-hour. A hobby load of 200 match-hours a month is about ₹720.

Total for a small always-on deployment: roughly **₹1,200 to ₹2,000 per month**. A dedicated `performance-1x` CPU for a busy server moves the compute line to about ₹2,700.

## Local development

Requirements: Go 1.25 or newer (matches the `go 1.25` directive in `server/go.mod`), Node 22 or newer.

```
# build the client once
cd client && npm install && npm run build

# run the server, serving the built client; 1v1 allowed and no fill wait for local play
cd ../server && go run ./cmd/riftd -static ../client/dist -min-team 1 -fill-wait 0
# open http://localhost:8080 and http://localhost:8080/?profile=2 in two separate
# windows side by side (a background tab pauses requestAnimationFrame and stops
# sending input; the profile parameter keeps the two accounts apart)
```

The server binds to `127.0.0.1:8080` by default; pass `-addr :8080` to accept connections from other machines.

Accounts live in memory unless `RIFT_PG_DSN` is set (for example `postgres://rift@127.0.0.1:5432/rift?sslmode=disable`); the schema is created on start. The Postgres adapter tests run when `RIFT_TEST_PG_DSN` points at a disposable database (they drop and recreate `accounts`); set `RIFT_REQUIRE_POSTGRES=1` to make a missing DSN fail instead of skip. Migrations run in one transaction under an advisory lock, writes are version compare-and-swap with a 2 s lock timeout, and transient failures (serialization, deadlock, lock timeout) surface as retryable.

Useful flags: `-arena open` (wall-free map), `-net-latency 60ms -net-jitter 15ms -net-loss 0.03` (condition every connection), `-replays DIR`.

Client hot reload: run riftd as above, then `cd client && npm run dev` and open http://localhost:5173 (the dev server proxies `/ws`).

Tests and checks:

```
cd server && go vet ./... && go test -race ./...
cd client && npm test && npm run build
RIFT_URL=ws://localhost:8080/ws npm run smoke     # two headless bots against a running riftd
go run ./cmd/riftd verify data/replays/*.replay.json
```

## License

MIT
