# Access control

Access control answers: **which client may reach which service/port on which
peer** (server or another client), and what metadata/notifications/status a
client may see or trigger.

## Step 1 - Configuration model and validation

Source: `internal/config/config.go` (`Access`, `ServiceConfig`, `File`,
`Validate`, `validateClients`, `validateServices`).

* Services are configured YAML entries:
  `name`, `owner` (server name or configured client), `ports` (port/protocol),
  `access`, `listen-address`, optional metadata/icon/sound/http/notification-url.
* `Access` is either `all`/`any`/`*` or an explicit client-name list.
  **Omitted/empty access means owner-only** (`Access{}.Allows(other)` is
  false. `Access.MarshalYAML` writes an empty list, never `all`). The owner
  always reaches its own services (`canAccess` client==peer).
* Validation enforces: names match `^[a-z0-9][a-z0-9-]{0,62}$`. Unique
  canonical loopback IPv4s inside `server.subnet` (inside `127.0.0.0/8`, at
  most /30, no network/broadcast, no 127.0.0.0/24 or 127.0.1.0/24). Unique
  composite public keys. `created-at` required. TLS/ACME mutual exclusion.
  Ports/protocols valid and unique per owner. Access list names must exist.
  `listen-address` must be a specific unicast IP. Notification URLs and
  icons/sounds validated. Unknown YAML keys are rejected
  (`KnownFields(true)`).
* Config writes are atomic `0600` (`writeFileAtomic`/`saveConfigAtomic`), and
  config reload parses/validates before swapping (`internal/server/server.go`,
  `reloadLocked`).

## Step 2 - Effective services: configured vs announced

Source: `internal/server/registry.go` (`servicesFor`,
`accessForLocked`, `findService`), `internal/server/session.go`
(`TypeServiceAnnounce` handling).

* A client may dynamically announce services (`TypeServiceAnnounce`). The
  announcement is bounded and validated before storage:
  * `validateAnnounceShape` runs **before** icon normalization: max 64
    services, max 32 ports/service, valid names/ports/protocols, duplicate
    checks, description ≤256 bytes, icon raw-size totals.
  * `normalizeAnnounceIcons` normalizes ports (`tcp`/`udp`, trimmed) and
    normalizes icons to ≤512×512 PNG via `config.NormalizeIconBase64`.
  * `validateAnnounce` then checks normalized PNGs/dimensions and total icon
    budget; fleet icon budget is checked under the state lock
    (`fitsFleetIconBudgetLocked`); announces are rate-limited per session
    (`allowAnnounce`, 10 per 10s).
* `servicesFor(peer, cfg, announced)` merges configured services for the owner
  with announcements:
  * if the name is configured, the **configured port list is authoritative**
    (an announcement cannot add/replace ports), while descriptive metadata may
    refresh if non-empty;
  * unconfigured announced services are added.
* `accessForLocked` returns the configured `Access` for owner+name; if no
  configured entry exists (announced/unconfigured), it returns owner-only
  (`Clients: [owner]`). Empty configured access is owner-only (no special
  case).
* `findService` matches port/protocol (protocol trimmed/lowercased) for the
  merged list.

## Step 3 - Topology filtering

Source: `Server.buildTopologyLocked` in `internal/server/registry.go`.

For each recipient client, the topology contains:
* the server peer (with only services the recipient may access),
* configured client peers with their public key and loopback IP (offline
  peers included without services),
* only services for which `accessForLocked(...).Allows(recipient)` is true
  (or all services of the recipient itself).

Client keys are public. Hidden service names/ports are not sent in the
topology. Client-side `listenerMgr.apply` validates the topology again before
binding anything (see Step 7).

## Step 4 - TCP data-path authorization

Source: `internal/server/server.go` (`acceptClientStreams`,
`routeClientStream`, `routePairing`), `internal/server/registry.go`
(`authorizeTarget`).

1. `acceptClientStreams` enforces `maxStreamsPerSession = 256`. Each accepted
   stream is routed on a goroutine.
2. `routeClientStream` drops unauthenticated sources, sets a 5s read deadline
   for the header, and decodes `protocol.DataHeader` (protocol/port/name
   lengths validated by `protocol.DecodeDataHeader`).
3. `ProtoPair` streams are routed **before service access checks** by
   `routePairing`: port must be 0, target must not be self/server, target must
   be live, source is re-encoded to the authenticated name, and
   `pairingLimiter` applies (2 concurrent / 10 starts per minute per client).
   Pairing carries no service traffic. The target authenticates the peer via
   the E2E handshake.
4. For TCP, `authorizeTarget(src.name, hdr.Target, hdr.Port, "tcp")` runs under
   one state read lock:
   * finds the service exposing that port/protocol on the target among the
     merged configured+announced services,
   * allows if source == target or `accessForLocked(...).Allows(source)`,
   * returns whether the target is the server and, if so, the configured
     `listen-address` resolved under the same snapshot.
5. Server-owned target: dials the returned `listen-address:port` with a 5s
   timeout and relays.
6. Client-owned target: looks up the live target session, charges the
   destination's stream count (max 256. Prevents one client exhausting a
   target's QUIC stream quota), opens a WebTransport stream to the target,
   encodes header `target`/`source = authenticated src.name`, and relays.
7. Client's header `Source` is never trusted. The server ignores it and writes
   the authenticated name.

## Step 5 - UDP datagram authorization

Source: `internal/server/server.go` (`acceptClientDatagrams`,
`routeClientDatagram`, `serverUDPWrite`, `serverUDPReadLoop`).

1. Datagram header is decoded. Must be `ProtoUDP` and have a non-empty
   payload.
2. `authorizeTarget(src.name, hdr.Target, hdr.Port, "udp")` applies the same
   service/access check and server listen-address snapshot as TCP.
3. Server target: `serverUDPWrite` forwards to the service using per-
   `(service, source client)` cached UDP sockets so replies return to the right
   client. Errors are logged. The keys are cleaned up on unregister.
4. Client target: constructs header with source = authenticated `src.name` and
   target/port unchanged, appends the original payload (E2E ciphertext for
   client-to-client), and sends via the target's WebTransport session.
5. Clients accept forwarded datagrams only for their exposed UDP services and
   require E2E decryption (for client peers) or authenticated server control
   responses; see [end-to-end-encryption.md](end-to-end-encryption.md).

## Step 6 - Notifications and reachability status

* **Service notifications:** `Server.handleServiceNotification` in
  `internal/server/notifications.go` requires the authenticated sender to own
  the service (`servicesFor(sender, ...)`), validates message/request ID/
  restriction list (≤256 names, valid configured clients with access, no
  self/duplicate), rate-limits per sender (`sess.allowNotify`, 10 per minute),
  attaches only server-configured sound/notification URL, and sends only to
  live clients with access + `service-notification` capability. Receivers
  validate `(owner, service)` against current topology and apply local per-
  service mute/global rate limit (`internal/servicenotify`).
* **Reachability status:** `Server.canReportStatus`
  (`internal/server/registry.go`) allows only the reported peer itself and
  only for a service that actually exists for that peer. `statusAllowedLocked`
  (`internal/server/statusfeed.go`) filters broadcasts and snapshots to
  recipients with access (or the owner). This prevents hidden service names
  leaking through the status feed and stops arbitrary-name cache pollution.

## Step 7 - Client listener and local service boundary

Source: `internal/client/listeners.go`, `internal/client/client.go`.

* `listenerMgr.apply` parses/validates the server-advertised mesh subnet
  (`parseMeshSubnet`: inside 127.0.0.0/8, network address, /30 or larger,
  not host-localhost ranges) and each peer IP (canonical loopback IPv4 outside
  127.0.0.0/24 and 127.0.1.0/24, inside the subnet). Invalid topology is
  ignored.
* For each advertised service/port it binds a local listener at the peer's
  loopback IP (max listeners 2048, max peers 256, duplicate IPs/keys handled
  deterministically, bind retries bounded). It never dials/binds arbitrary
  server-named local ports for its own services:
  `exposedService(proto, port)` checks the client's own service list before
  incoming E2E streams/UDP are delivered to `localServiceAddr()`.
* Local UDP sockets are per `(source peer, port)` (max 256, LRU eviction), so
  responses from one local service go only to the peer that sent the datagram.
* Topology is deduplicated/capped by `sanitizeTopology`
  (`internal/client/topology.go`) before trust/listener/UI processing.

## Step 8 - Service configuration requests (admin approval)

Source: `internal/server/service_requests.go`,
`internal/server/webui_service_requests.go`.

* Announced services that are not configured (and do not match an existing
  configured service by exact name+ports) are tracked in
  `service-requests.json` (`0600`, debounced. Caps 256 total / 64 per owner.
  Icon budget. Validated on load).
* Admin `POST /api/service-requests/accept` (authenticated web UI + CSRF,
  serialized by `configWriteMu`) re-validates the request, re-checks owner
  exists and port/name conflicts against the current config, appends a
  `ServiceConfig` with **owner-only access**
  `Access{Clients: []string{owner}}` and no admin-only fields, validates,
  saves atomically, removes the request, reloads. Reject is serialized with
  the same lock. `RemoveSatisfied` prunes requests already covered by config.

## Step 9 - Reload, revocation, and lifecycle

Source: `Server.reload`/`reloadLocked` in `internal/server/server.go`,
`Server.controlLoop`/`armSessionExpiry` in `server.go`/`session.go`.

* `reload` acquires `configWriteMu` (same lock as web UI config writers), reads
  and validates the file, then swaps state atomically. Invalid files keep the
  previous config.
* Eviction: removed clients, changed public key or `created-at`, expired keys,
  and server-name changes close the session and drop announcements. Listen/TLS
  changes log a restart-required warning (active listener/TLS stays until
  restart).
* `register` revalidates current config/key/created-at/expiry after auth, so a
  config reload during a handshake cannot register a revoked client.
* Key expiry is enforced by `armSessionExpiry` timer, `controlLoop` checks,
  and reload eviction. Created-at is required (zero fails closed).
* **Known limit:** access narrowing takes effect for new streams/datagrams
  (and `authorizeTarget` uses one snapshot per connection). Already-established
  long-lived TCP tunnels and cached server UDP sockets are not forcibly closed
  by a config reload. Revoke/remove the client or restart to cut existing
  tunnels.
* Announcement ports/protocols are normalized. `TypeServiceStatus` handling
  has a 100ms per-session throttle. Control-loop log lines are rate-limited.

## Key source files/tests

* `internal/config/config.go` - schema, `Access`, `Validate`,
  `EffectiveSubnet/LocalIP`, `NextFreeLocalIP`
* `internal/server/registry.go` - `servicesFor`, `accessForLocked`,
  `authorizeTarget`, `buildTopologyLocked`, `validateAnnounce*`,
  `canReportStatus`
* `internal/server/server.go` - routing, reload, eviction
* `internal/server/join.go`, `internal/server/notifications.go`,
  `internal/server/statusfeed.go`, `internal/server/service_requests.go`
* `internal/client/listeners.go`, `internal/client/topology.go`
* Tests: `internal/config/config_test.go`,
  `internal/config/hardening_test.go`, `internal/server/registry_test.go`,
  `internal/server/hardening_test.go`, `service_requests_test.go`,
  `notifications_live_test.go`, `webui_service_requests_test.go`
