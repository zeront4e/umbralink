# HTTP API

umbralink can expose a local, token-protected HTTP API to software on the same
host. The server and every GUI client expose the same action API and the same
core mechanism. Each running process has its own settings, access tokens,
listener and access log. A token created in the client UI is valid only for
that client process. A token created in the server web UI is valid only for the
server process.

The API is **off by default**. The default listener is
`http://127.0.0.1:8008`. The server is not privileged: the server is also a
service owner, so `get-status` reports the server's own services just as a
client reports its services. Role-specific actions may be added later. They
still use this same contract.

## Where to obtain an access token

Tokens are created only in the instance's UI. There is deliberately no HTTP
action to create or list token secrets.

- **GUI client:** open **Settings → HTTP API → Create access token**.
- **Server:** open the server web UI, select the **HTTP API** tab, and choose
  **Create access token**.

Give the token a label that identifies the software using it. The token is
shown **once** in a modal. Copy it then. The store keeps only a SHA-256 hash
and the UI cannot reveal it again. If it is lost, revoke that token and create
a new one. The UI's token row has an **Access log** button (pre-filtered to
that token) and a **Revoke** button with a confirmation modal.

Send the token on every action call:

```http
Authorization: Bearer ulapi_v1_...
```

The token is never accepted in a query parameter. A revoked token fails on the
next request with `401`. Token management is intentionally absent from the
public API so a stolen token cannot mint a replacement for itself.

## Enabling the API

In the client Settings tab or the server web UI HTTP API tab:

1. Choose **Enable HTTP API**.
2. Set the listen interface (an IP address) and port. Defaults are
   `127.0.0.1` and `8008`.
3. Choose **Apply**.
4. Create at least one access token.

The API can be enabled with zero tokens, but every action request then fails
with `401`; the UI warns about this. The desired setting and the actual
listener are shown separately. If binding fails, the previous listener (if
any) stays active and the UI displays the bind error. Applying a new address
binds the new listener before closing the old one.

Both the server and a client on the same host default to port 8008. Give them
different ports if both are enabled. A port collision is reported as a bind
error, never resolved silently.

The API uses plain HTTP. Binding to anything other than loopback requires an
explicit warning confirmation in the UI, because tokens and responses cross
the network unencrypted. Use a loopback bind (or a TLS-terminating local proxy)
unless that is acceptable.

The API runs only while its process runs. Closing the GUI client or stopping
the server stops that instance's API. It does not depend on an active tunnel:
a client can answer `get-status` while disconnected.

## URLs and discovery

| URL | Purpose | Authentication |
|---|---|---|
| `/api/docs` | Swagger UI, with an **Authorize** button for trying actions | none |
| `/api/openapi.json` | OpenAPI 3.0 document generated from the action registry | none |
| `/api/v1/actions/<name>` | One action, always `POST` | Bearer token |

Swagger UI assets are embedded, so the documentation works without internet
access. The documentation endpoints expose only the API shape, never instance
data. Every action endpoint is authenticated.

Minimal call after creating a token in the UI:

```sh
curl -sS -X POST http://127.0.0.1:8008/api/v1/actions/get-status \
  -H "Authorization: Bearer $UMBRALINK_API_TOKEN"
```

Swagger's **Authorize** button accepts the token as an HTTP bearer value. The
token is not persisted to browser storage. It is kept in memory while the page
is open. Do not use Swagger on an untrusted browser profile.

## Action protocol

An action is an RPC-style call, not a REST resource:

- Every action is `POST /api/v1/actions/<kebab-case-name>`.
- Request bodies are optional JSON objects. An action with no input accepts an
  empty body or `{}`. An action that accepts optional input accepts an empty
  body as all-default values.
- A non-empty body must use `Content-Type: application/json`.
- Unknown request fields, trailing JSON, non-object JSON and malformed JSON
  are rejected. Validation is never silently relaxed.
- Successful actions return `200` or `201` with JSON when they have a result,
  or `204` with no body when they do not.
- Technically GET-like actions (`get-*`) are still POST, named after their
  intent. Use `create-*`, `update-*` and `remove-*` for mutations.
- Errors always use `application/problem+json` (RFC 9457). `code` is the
  stable machine-readable value; `detail` is for humans.

Recommended status codes:

| Status | Meaning |
|---|---|
| `200` / `201` | Action succeeded, with a JSON result |
| `204` | Action succeeded with no result |
| `400` | Malformed JSON, trailing data, unknown fields or wrong content type handled as a request error |
| `401` | Missing, malformed, unknown or revoked bearer token |
| `403` | Reserved for a future authenticated token that lacks permission |
| `404` | Authenticated caller named an action that does not exist |
| `405` | Action path called with a method other than POST |
| `409` | Request conflicts with current state |
| `413` | Request body exceeds 1 MiB |
| `415` | Non-empty body without `Content-Type: application/json` |
| `422` | Valid JSON that fails action-specific validation |
| `500` | Unexpected failure; details are in the instance log, not the response |
| `503` | An action dependency is temporarily unavailable |

Authentication runs before action lookup and method checks. An unauthenticated
request to an unknown action therefore gets `401`, not `404`; callers cannot
use the API to enumerate actions. The access log records every action request,
including rejected and unknown ones.

## Data types and compatibility

The contract lives in `internal/httpapi/types.go`. Public API types are
deliberately separate from the internal protocol and configuration structs:
the latter contain fields that must not leak (peer keys, join paths, pins) and
change on their own schedule. Within the public contract, shared domain types
are reused: services use the same `Service`, `ServicePort`, `TransportProtocol`
and `Reachability` types everywhere, rather than a different ad-hoc shape per
action.

Conventions:

- Fixed vocabularies are named string enum types, not booleans or free-form
  strings. `unknown`, `reachable` and `unreachable` are distinct service
  states.
- Absent optional fields are omitted. Lists that are part of a response are
  arrays (empty `[]`), never `null`.
- Times are RFC 3339 UTC. IDs are opaque strings.
- Requests and responses are concrete named structs with `doc` tags for
  generated schema descriptions. Do not add a free-form `any`/map bag.

Versioning:

- The major version is in the path (`/api/v1`). v1 is additive only.
- Never remove or rename a field, change its type or meaning, or add a value to
  a response enum in v1. Breaking changes require `/api/v2`.
- New request fields must be optional. Since unknown request fields are
  rejected, clients must not send a field before the server version supports
  it.
- Response consumers must ignore unknown fields and unknown enum values added
  in a future compatible release.
- OpenAPI is generated from the registered action and Go types at runtime, so
  the docs cannot drift. Contract tests cover the generated paths, summaries,
  schemas and action decoding.
- `internal/httpapi/testdata/openapi.golden.json` is the reviewed v1 schema
  snapshot. `TestOpenAPIGolden` fails on any schema change until it is
  deliberately regenerated with `UPDATE_OPENAPI_GOLDEN=1 go test ./internal/httpapi`.
  Regenerating is required for additive changes too, which makes accidental
  contract changes visible in review.

## Endpoints

### `get-status`

`POST /api/v1/actions/get-status`

**Purpose:** return a point-in-time snapshot of the serving instance and its
reachable peers. It is read-only and does not count as tunnel activity, so
polling it cannot keep an idle connection alive.

**Request:** no body (empty or `{}`).

**Response:** `200 application/json`, `GetStatusResponse`:

```json
{
  "instance": { "kind": "client", "name": "alice" },
  "version": { "version": "2.0.2" },
  "generatedAt": "2026-12-24T12:00:00Z",
  "client": {
    "connection": {
      "state": "connected",
      "server": { "id": "home", "name": "Home server" }
    },
    "servers": [
      { "id": "home", "name": "Home server", "host": "vpn.example.com", "port": 8443, "connected": true }
    ],
    "peers": [
      {
        "name": "home",
        "kind": "server",
        "connected": true,
        "localIp": "127.0.42.1",
        "services": [
          {
            "name": "web",
            "description": "Internal dashboard",
            "http": true,
            "ports": [{ "protocol": "tcp", "port": 8080 }],
            "reachability": "reachable"
          }
        ]
      }
    ]
  }
}
```

A server response populates `server` instead of `client`:

```json
{
  "instance": { "kind": "server", "name": "server" },
  "version": { "version": "2.0.2" },
  "generatedAt": "2026-12-24T12:00:00Z",
  "server": {
    "services": [
      {
        "name": "web",
        "http": true,
        "ports": [{ "protocol": "tcp", "port": 8080 }],
        "reachability": "reachable"
      }
    ],
    "clients": [
      {
        "name": "alice",
        "localIp": "127.0.42.2",
        "connected": true,
        "services": []
      }
    ]
  }
}
```

Hints:

- A client's `servers` comes from its saved server list. `connected` is true
  only for the server of the active session. Join paths, pins and identity keys
  are omitted.
- A client's `peers` comes from the current access-filtered topology, excluding
  the client itself. `localIp` is the loopback address that software on that
  client host can dial. The service ports are the peer's exposed ports.
- A server's `clients` lists all configured clients and their `connected`
  state. Services are populated only for connected clients. A server API has
  no dialable local endpoint for a remote client's services. Each client's own
  API is the place to obtain its reachable peer addresses.
- `reachability` is `unknown` until a probe/status result is known. Connected
  is not the same as reachable.
- Service icons, access lists and public keys are not included.

### `send-service-notification`

`POST /api/v1/actions/send-service-notification`

**Purpose:** broadcast a notification for one of the services this client
provides to the other connected clients that are allowed to access it.
Client-side only. Requires a valid Bearer token from this client's API.

**Request:** required JSON object (`SendServiceNotificationRequest`):

```json
{
  "service": "service-a",
  "message": "The backup finished.",
  "optionalClientRestriction": ["device-c", "device-d"]
}
```

- `service` (required): name of a service **this client provides** (a service
  configured for it on the server, or one announced from its My services).
  The authenticated client is the service owner; a client can never send a
  notification for another client's or the server's service.
- `message` (required): notification body, 1-2000 characters.
- `optionalClientRestriction` (optional): if omitted or `[]`, every connected
  client with access to the service receives the notification. If non-empty,
  only the listed connected clients receive it; every listed client must be a
  configured client that has access to the service, and duplicates or the
  service owner itself are rejected with `422`.

**Response:** `204 No Content` (no body). Rejections:

| Status | Code | Meaning |
|---|---|---|
| `422` | `invalid-service`, `service-not-found` | the service name is invalid or is not provided by this client |
| `422` | `invalid-message` | missing or too-long message |
| `422` | `invalid-restriction` | invalid, duplicate, unknown or unauthorized restricted client, or the service owner itself |
| `503` | `not-connected` | this client has no active session |
| `503` | `notifications-unsupported` | the connected server does not advertise service-notification support |
| `503` | `notification-timeout` | the server did not acknowledge the request in time |

**Delivery:** the server validates ownership and recipient access, then pushes
a `ServiceNotification` control message only to the selected connected clients
that also advertised the service-notification capability (older clients are
skipped rather than disconnected). The notification title is the service name,
the icon is the service icon, the sound is the service sound configured in
the server UI for that service (WAV/OGG/MP3, optional), and the click target
is the optional server-configured `notification-url` for that service (the
sender cannot set or override it).

Receiving clients apply their own settings before displaying anything: a
per-service mute toggle (Services tab → Notifications), a local per-service
sound override, a local global custom sound, and a sliding-window rate limit
(default 10 notifications per minute). Local sound precedence is per-service
override > local global sound > server-configured service sound > OS default.
Notifications suppressed by mute or the local rate limit are not shown.
Broadcasting does not count as tunnel activity, and sending clients do not
receive their own notification.

## Access log

Every request to an action path is recorded, whether it succeeded, was
malformed, targeted an unknown action, or failed authentication. The Swagger
UI page/spec and action requests are logged. Individual embedded Swagger
assets are excluded so the log stays useful. Entries contain:

- time, endpoint path, HTTP status and duration;
- source host, if available;
- token ID when the request authenticated (never the token secret).

Request and response bodies, query data and the Authorization header are never
logged. Failed authentication therefore has no token attribution. Entries are
best-effort persisted as JSON lines in `http-api-access.jsonl`, rotated at
2 MiB with one previous generation, and a recent in-memory tail is always
available. A logging error is surfaced in the UI and the instance log without
failing the API request.

The per-token **Access log** modal shows entries attributed to that token.
The **View all API requests** action shows unattributed requests too.
Revoking a token does not delete its historical entries.

## Storage and lifecycle

Each instance stores API state separately from its normal configuration:

- `http-api.json`: desired listener settings plus up to 256 token records
  containing IDs, labels, creation times and token hashes (never plaintext
  tokens). Written atomically with mode `0600`.
- `http-api-access.jsonl` (plus `.1` after rotation): the bounded access log.

On the server both live beside `configuration.yml`. On a GUI client they live
in the client data directory and follow a data-directory change. As with the
other stores, changing the directory does not move existing files, it makes
the new directory the save location from then on.

A corrupt `http-api.json` fails closed: the API does not start and the UI shows
the error. It is never silently replaced with an empty token list.

## Adding an action

Add it in the host adapter package (server or client), not by hand-writing a
route:

1. Define concrete request/response types in `internal/httpapi/types.go` or
   alongside the action contract, reusing existing domain types. Add `doc` tags.
   Use `NoRequest`/`NoResponse` where applicable.
2. Register an `ActionSpec[Req, Resp]` with `httpapi.Register` or the helper
   that wraps it. Supply a non-empty `Summary`, useful `Notes` (especially
   where to obtain a token or which other action gives needed IDs), the
   appropriate success status and a handler.
3. Return `ProblemError` values (`BadRequest`, `Unprocessable`, `Conflict`)
   for controlled failures. Do not format raw error strings into responses.
4. Make the handler read host state through a thread-safe snapshot. Never
   mutate Fyne widgets or transport state directly from an HTTP goroutine.
   Decide explicitly whether the action counts as tunnel activity. Queries
   should not.
5. Add tests for decoding, status codes, schema presence and the real adapter.
6. Update this document and any example payloads.

Registration automatically adds the path, POST-only route, strict decoder,
error handling and Swagger operation. The action name must be lowercase
kebab-case. A test asserts every registered action has a summary and a
generated operation.

## Implementation map

- `internal/httpapi/`: pure-Go API contract, action registry, token/settings
  store, access log, listener manager, OpenAPI generator and embedded Swagger
  UI. It must not import Fyne, `internal/server` or `internal/client`.
- `internal/server/httpapi_adapter.go`: server status snapshot and startup.
- `internal/server/httpapi_webui.go`: authenticated/CSRF-protected server web
  UI management endpoints for settings, tokens and logs.
- `internal/ui/httpapi.go` and `internal/ui/httpapisettings.go`: client status
  snapshot, API lifecycle and Fyne settings UI.
- `internal/server/webui/src/pages/HttpApiPage.jsx` and `internal/server/webui.html`: server web UI tab
  and modals.
