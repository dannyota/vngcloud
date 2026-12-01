# Decision reads

Status: Accepted. Owner decision: fail closed.

Use one internal transport and core mechanism for reads that decide
whether a write can run or has settled, and reads that supply a later request.
A decision read admits only a direct, screened, strictly decoded response.
A consuming request rechecks its sources against credentials admitted through
the start of each attempt. The service still owns resource identity, allowed
transitions, and the meaning of absence.

## Scope and choice

The existing JSON transport can classify an oversized error from its HTTP
status. `IsNotFound` recognizes that status, and callers such as the server
delete waiter treat it as settlement. Strict JSON validation also accepts a
lone case-folded field. Credential histories can be accumulated after a send,
and a check made while decoding a reply predates credentials selected for the
next request. See [transport](../../internal/transport/transport.go#L256),
[error classification](../../internal/core/errors.go#L97),
[server wait](../../compute/waits.go#L215),
[field matching](../../internal/jsonresponse/strict.go#L154),
[quota reads](../../monitor/quotas.go#L85), and
[check-alarm reads](../../monitor/checkalarms.go#L245).

An opt-in request mode covers private guards, settlement, pagination, fan-out,
project and catalog resolution, and side-effect-free quotes that inform a
write, including read-only operations with these dependencies. An ordinary
one-shot inventory read keeps its current decoding and error behavior. A
public read reused by a guard needs a private decision path or an internal
mode on the shared implementation. The SDK adds no public configuration,
flags, dependencies, or response fields.

Separate service helpers can express resource rules but duplicate the retry
and credential boundary. Applying the strict mode to every read would also
change inventory compatibility. The scoped mode puts common enforcement at
the send and receive boundaries and keeps route-specific evidence in services.

## Request mode and strict decode

- A decision request declares its expected route, success schema, response cap,
  and optional absence rule. The route comes from the configured, validated
  endpoint and the operation's typed route builder. The descriptor covers
  method, scheme, authority, escaped path and query, including the selected
  account, project and region wherever the service places them. Check scope
  headers where applicable. Compare the final request identity with this
  descriptor at dispatch and with the request associated with the response.
  A `Location` header or a value from a reply cannot select a host.
- Force `NoRedirect` for decision reads, writes they authorize, and all
  requests carrying derived values. Refuse all 3xx and bypass caller redirect
  hooks. Keep existing bounded retries, refresh and `Once` rules subject to
  target and identity continuity. A caller-supplied `RoundTripper` is a
  trusted SDK boundary.
  [Go HTTP client contract](https://pkg.go.dev/net/http#Client)
- Before decode, read to EOF under the existing uncompressed cap and check
  close errors. The default cap is 8 MiB, with smaller service caps retained.
  Screen the whole body before projection. Keep guarded captures disabled and
  use safe fixed errors and operation metadata in debug output.
- Use a private wire projection and one complete JSON value with exact field
  names, case sensitive at every consumed layer. Reject duplicate keys even
  in ignored subtrees, lone case variants of known fields, malformed UTF-8 or
  JSON, trailing data, wrong types, and missing or null required fields.
  Use literal JSON tags or exact Go field names. The route schema declares
  ignored extension fields and exact aliases where the wire evidence needs
  them. Reject undeclared fields in closed projections. In an open projection,
  ignore unconsumed extensions after duplicate and credential checks. Two
  spellings that set one field are a duplicate. A raw envelope, map, or custom
  unmarshaler must pass exact validation at each consumed nested layer before
  it supplies a decision. Keep the existing behavior of Go-facing public
  models.
  [Go JSON field matching](https://pkg.go.dev/encoding/json#Unmarshal)
- Services validate required fields and compare returned ID, ownership, scope,
  status and paging before using the typed result. They can accept a bodyless
  success only on a route that defines it. An incomplete or contradictory
  result cannot authorize a write or settle an outcome.

## Guarded write target and identity

At successful preflight, freeze the logical resource and the expected write
request. The service maps the guarded resource to the mutation's wire route
using its typed builder. The binding includes product, action, exact resource,
project, region, and effective account or principal. Include parent IDs and
scope selectors carried in headers, query or body. Caller-supplied and
configured selectors participate even when the read supplies no request data.
Guard reads and mutations may use different methods and paths. The service
must prove that both address the same logical target. For example,
`DeleteVolume` binds the volume, project and region from its checked detail
to the DELETE descriptor. On each attempt compare the actual request and
scope selectors with the frozen descriptor. A retry cannot rebuild or
retarget that decision. [Volume dispatch](../../volume/delete_volume.go#L51)

For each authenticated baseline, preflight recheck and settlement request,
bind its evidence to the actual credential on the verified exchange. The
scope records the issuing authority, effective account, authenticated
principal and applicable project. Use service-evidenced scope or an
independent authoritative identity read, such as IAM `auth/userinfo` for a
supported bearer. Use stable typed IDs and verified project membership when
needed. A displayed username, endpoint, caller-configured project, token
cache key, provider object or unverified token claim supplies no proof.
For a service that authenticates an explicit target with an opaque API key,
a matched authenticated guard can bind that exact key and resource scope.
Changing the key still requires independent proof of the same identity.

The same credential can reuse a binding already proven in this operation.
Admit a new credential before an identity probe or resource attempt can send
it. Use an existing auth contract that proves its principal and scope, or
verify the selected credential on an evidenced identity route authorized to
receive it. The probe establishes the binding and uses those exact bytes
without provider refresh or redirect. Apply the same bounded screening and
exact decoder, and count the probe against applicable read limits. Store the
binding privately within the scope. Pin the verified credential for the
consuming attempt. A concurrent refresh cannot replace it after verification.
If the provider or service lacks a supported proof, stop at credential change.
A different account, principal or project aborts the operation even when the
wire URL is identical. Never rebase a guarded write onto the new identity.
The same binding applies to decision caches, absence, and reconciliation.
[IAM caller identity](../../iam/caller.go#L40)

The ID-less Synthetic quota DELETE requires verified account and principal
continuity from its first quota read through the recheck, send and wait.
If a custom provider switches from account A to B, a matching route or quota
body cannot authorize any DELETE or settle A's attempt. A local mismatch
before a send returns `InvalidResponse`. When the write may already have
reached the service, retain settlement uncertainty and stop further sends.
[Quota DELETE dispatch](../../monitor/quotas_lifecycle.go#L562)

## Absence evidence

An internal proof value binds an authoritative absence response to the request
descriptor and its declared rule. The usual wire status is HTTP 404. A typed
application envelope can supply an equivalent signal where the route specifies
it. Only transport can create proof after the following checks.

1. A direct response came from one attempt on the exact method, route and
   scope. No redirect, intermediary response known to be unrelated to the
   target, or request identity mismatch qualifies.
2. The complete uncompressed body fits the cap, and read and close succeeded.
   Screen bytes and decoded keys and values against the operation's credential
   snapshot. A reflection, unsupported encoding, unreadable body or failed
   screen disqualifies the response. An empty body passes screening and still
   needs permission from the route rule.
3. The rule identifies an authoritative absence response for this exact route.
   It specifies accepted bounded body shapes or literals, including zero
   bytes where evidence permits them. A JSON rule uses the strict decoder. An
   S3 rule uses the bounded XML reader for a nonempty body. A generic gateway
   error or a 404 from a list, usage, or another route cannot prove the target
   is absent. A service may declare corroboration on an exact nested list
   route under a stronger, independently proven rule, as in GLB. Where
   current evidence cannot establish a rule, refuse the signal and keep any
   independent, documented settlement path. Route binding and TLS prove the
   contacted endpoint. Service evidence still defines what its reply means.

Core exposes `NotFound` with `ErrNotFound` for proven absence presented as a
missing result. Internal guard and wait code consumes the proof bound to its
own target. A status, public `IsNotFound`, or `ErrNotFound` from another path
cannot substitute for the proof. Keep `IsNotFound` compatible for ordinary
reads. For unproven HTTP or envelope absence on a decision path, keep the
observed signal private. Public errors and secondary return values must not
expose an absence status, provider code, or sentinel that fallback logic can
promote to `NotFound`. A service adapter preserves the safe classification
and sentinel. A decision route cannot accept an absence candidate as ordinary
success. A service may independently prove absence by complete, matched
inventory or an explicit terminal state where permitted.

Before a write, unproven absence refuses and sends no mutation. Proven absence
of a required target returns `NotFound`. A guard read whose only role is to
report a missing target keeps today's `NotFound` (exit 4) for an unproven
404, because no write follows it; fail closed applies where a 404 would
settle a write, skip a guard, or let a write proceed. A confirmed-empty prerequisite can
allow a create only under that operation's existing contract. During settlement
of an accepted or possibly sent write, a proven 404 can settle, mean pending,
or corroborate other evidence according to the operation. An unproven absence
ends confirmation with the operation's unsettled outcome. It retains safe
partial state and the open record subject to the exhaustion rule below. It
cannot authorize another write or resend. Existing definite HTTP refusals
retain their classification except when evaluated as absence evidence under
this contract. `NoWait` keeps its documented acceptance semantics.

## Credential observer and derived values

Use one transport-owned observer per decision operation, shared by its nested
reads, quotes, writes, and reconciliation. Core starts or inherits the scope.
Concurrent top-level calls have separate scopes. An open attempt keeps its
scope while reconcilable and under the existing ledger lifetime. Never persist
credential history. Reuse the Compute and Monitor limit of 256 distinct
nonempty values. Add a 1 MiB aggregate raw byte limit per scope to bound memory
with custom credentials. Count each value once. Preserve previous credentials
through refresh, never evict, and make exhaustion sticky. Synchronize admission
and snapshots.

The set includes provider credentials already admitted to the operation,
current and earlier request bearers and API keys, and other secrets the guarded
operation already screens, such as supplied passwords or signed-client keys.
Register known secrets when available. For guarded requests use the existing
cookieless read approach and refuse unobserved authentication channels. Keep
caller input, trace-only redaction values and derived request values separate
from credentials. Auth exchange and credential-cache rules stay with their
existing owners. The bearer produced by an exchange joins this scope before it
can authenticate a guarded resource request.

A service registers each response-derived source as it selects a typed value
from validated data. The source records which trusted operation supplied it and
binds it to the request slot that consumes it. This includes cache hits and
values calculated from replies, such as the next offset or a quote quantity.
Keep original selected values and the semantic values passed to the final
serializer. Declare the source-bearing slots in the internal request builder.
Require a bound source for each such slot at dispatch. Match it to the actual
route segment, query parameter, service header or body field so a caller cannot
screen one value and send a different one. Register all read fields copied
into a full PUT, including preserved entries. Attach a scoped source when
reusing cached values and record whether they came from configuration or a
reply. Legacy cached data without enough provenance must be read again under
decision mode before use.
Store validated cache values and provenance only, without captured bodies or
credential histories. Source records live with selected values and the bounded
paging or fan-out work that needs them. A mutation acceptance that supplies a
later request, such as a created ID used for polling, registers that source
from its screened, exact acceptance projection under the same scope.

For each attempt, construct the final request and select its actual outbound
credential. Admit new credentials, take an operation snapshot and screen
registered values immediately before handing off the attempt. Check raw and
semantic forms, including decoded escapes and the canonical decimal text of
numeric sources. Match nonempty credential substrings in these values. Screen
only the bound source values and their actual serialized representation to
avoid comparing a request's authentication header with itself. Never scrub a
source and proceed. Refuse the attempt if binding, screening or admission
fails. Admit and check again for each retry and the resend after 401, even if
the URL and body are identical. Apply the same full-snapshot rule before
projecting a guarded result or recording proof. A set that exhausts while a
confirmation is in flight cannot settle that write.

Serialize the admission, snapshot and authorization of dispatch within a scope.
Release the observer lock at handoff without holding it across network I/O.
Later admissions apply to later handoffs; an in-flight attempt keeps its fixed
credential. Suppress automatic HTTP replay that could send bytes again below
this boundary, reusing the existing non-rewindable `Once` request construction
for guarded attempts without removing their allowed SDK read retries. Keep
any unsent connection recovery subject to the same dispatch invariant.

One finalize rule decides every scoped outcome from a single snapshot: on
exhaustion it clears response-derived output, returns `NotSettled` when
transport recorded a possible mutation handoff and `InvalidResponse`
otherwise, and keeps the sentinel. Public methods apply it once at their
boundary; nested helpers inherit the scope. Retained-scope quota mutations
apply the same rule under their attempt lock, taken before the scope lock.

On exhaustion return an internal `ErrCredentialLimit` sentinel via `errors.Is`
with `InvalidResponse`, a fixed safe message and `Retryable: false`. Admit the
candidate before recording it as sent, logging the attempt or calling the
resource transport. `NotSent` is true only when no attempt of that request could
have reached the server, so it remains false after an earlier 401. An operation
that already has an accepted or possibly sent mutation reports its unsettled
outcome and keeps the safe sentinel in its cause. Use the sentinel for overflow
handling at every adapter. Reuse existing redaction primitives and the
[security contract](../../instructions/security.md).

Exhaustion invalidates earlier screening snapshots. While holding the scope's
state lock, stop further admissions and invalidate retained response-derived
values and proof. At final projection, clear all response-derived fields
from partial output and error details, including earlier rows, IDs, numeric
values, and metadata. Clear the same data from open records, including
order IDs, quota snapshots, frozen terms, and reconciliation closures that
capture them. A stale snapshot cannot sanitize a value against a credential
that admission rejected. Preserve only fixed safe metadata, such as the
operation, send stage and unsettled marker. Before dispatch, a new refused
attempt creates no open record. After possible dispatch, keep the write block
using a local operation or scope key independent of discarded fields. Widen
the block to the client/service scope if its narrower key relied on discarded
values. Clearing data never releases the block. Keep it for the record's
lifetime unless a supported recovery path proves the exact prior outcome.
If the remaining evidence cannot establish that outcome, report unsettled
with the service's manual reconciliation guidance. Concurrent completion
must check exhaustion before it commits a result, stores a cache value, or
exposes a projection.
[Monitor result handling](../../monitor/quotas_write.go#L267)

## Public outcomes

| Decision outcome | SDK sentinel | Decision cause or API error code | CLI envelope code | Exit |
|-|-|-|-|-|
| Invalid redirect, decode, absence, target, principal, or source before a mutation may have been sent | Observer exhaustion also matches internal `ErrCredentialLimit` | `InvalidResponse` | `InvalidResponse` | 1 |
| Invalid or unavailable settlement evidence under the shared write outcome | `ErrNotSettled` | `InvalidResponse` for a rejected decision, including observer exhaustion | `NotSettled` | 1 |
| CDN or Monitor toggle could have been sent but its state change is still unconfirmed | `cdn.ErrStatusUnconfirmed` or `monitor.ErrStatusUnconfirmed` | `InvalidResponse` when a decision response or check fails | `StatusUnconfirmed` | 1 |
| S3 DELETE received an unproven 404 after dispatch | `storage.ErrObjectDeleteUnconfirmed` | `InvalidResponse` | `ObjectDeleteUnconfirmed` | 1 |
| Pricing discovery or estimate cannot complete under its existing partial-result policy | `pricing.ErrDiscoveryIncomplete` | `InvalidResponse` for the rejected decision | `DiscoveryIncomplete` | 1 |
| Monitor quota status snapshot cannot complete under its existing partial-result policy | `monitor.ErrQuotaStatusIncomplete` | `InvalidResponse` for the rejected decision | `QuotaStatusIncomplete` | 1 |
| Proven absence reported as a missing required target | `ErrNotFound` | `NotFound` | `NotFound` | 4 |
| Existing input or guard refusal, such as refusing to create an already present target | `ErrInvalidInput` | Existing SDK input error | `InvalidUsage` unless the error carries a specific code, such as `InvalidInput` (alarm history range) or `ReadOnly` (quota writes); the CLI keeps that code | 2 |

Keep CLI flags, successful stdout, partial-output field definitions, and the
stderr envelope. Apply the exhaustion rule before rendering partial output.
The CLI selects the operation-level code in the table before an inner
`APIError`. SDK callers can inspect sentinel identity with `errors.Is` and
inspect the safe decision cause separately. Ordinary auth, permission,
cancellation, timeout and other safe causes retain their existing identity.
An unproven 404 moves from exit 4 or false settlement with exit 0 to exit 1.
A valid proof still completes a documented wait with exit 0.
[CLI classifier](../../internal/cli/errors.go#L203)

## Site changes and design precedence

| Site | Decision and behavior |
|-|-|
| Compute and Volume | Server and volume delete waits require exact detail proof or an existing explicit terminal state. Server cleanup requires proof for each attached volume before declaring it gone. Create or attach visibility waits accept only a proven 404 as pending where already permitted. |
| vNetwork | VPC and route-table delete waits require detail proof. An ACL that vanishes during the subnet dependency guard needs exact proof before the guard skips it. Migrate VPC, subnet, ACL, virtual-IP and route visibility waits where 404 currently keeps polling. For route-table PUT, validate both snapshots and bind the echoed route fields and discovered IDs to the full PUT, including unchanged entries. |
| vDNS, vLB, vCR and vDB | Zone and record waits, load balancer/listener/pool/policy waits, repository deletion and database deletion use exact evidence. Pending creation or convergence branches in these services also require proof. The vLB certificate's secondary lookup keeps its existing evidence rule and cannot promote unproven 404. |
| GLB | Apply exact decision reads to [parent create/delete](glb-create.md) and [child writes](glb-pool.md). For an accepted child DELETE, the exact child detail's proven 404 or screened `500 internal_error` corroborates a complete list under the still-present, matched parent that omits the child and preserves intended survivors. On pool delete only, once the complete pool list omits the pool, a separate proven 404 or screened `500 internal_error` at that exact pool's group-list route can corroborate that its expected group is gone. A valid complete group list omitting the group also qualifies. A group-list error has no weight while the pool is listed. Each error signal requires its own route and body rule. Parent loss, incomplete inventory or missing survivors leaves deletion unsettled. |
| Private endpoint and NAT | Align [endpoint create/delete](endpoint-create.md), [endpoint lifecycle](network-endpoints.md), and [NAT writes](network-writes.md) with shared decisions and sources for project, region, VPC, catalog, quote and confirmation. Supersede private transport proof and credential logic. Keep complete scoped list absence and any additional lifecycle evidence required by each design. List 404 supplies no proof. |
| VKS | `DeleteCluster` uses exact preflight, a bound single DELETE, and exact detail confirmation. It keeps [its stricter rule](vks-create.md): preflight and confirmation use the same credential, because a 404 can also mean the cluster is outside the caller's access; principal-continuity rotation does not apply. Only proven absence under that credential sets `Deleted=true`. An unproven 404, or a 404 after any credential change, yields `NotSettled` with `Deleted=false`. |
| CDN toggle | Enable and disable use strict direct decision reads for the baseline, state confirmation, and the 401 diagnostic. Bind the checked CDN and API-key identity through the one PUT. The diagnostic can replace a 401 with `NotFound` only on the [evidenced CDN absence envelope](cdn-api.md): HTTP 200 on the exact detail route with `success: false`, `code: 500`, `message: null` and `data: ""`. An HTTP 404 `problem+json` (the unknown-route form) or any other unproven reply keeps `Unauthorized`. Preserve the existing status-unconfirmed and settlement distinctions. |
| Tagging | Use exact direct snapshots for tag and untag. Bind the checked resource and project to the full PUT and register each retained user tag key and value copied from the read. Preserve system-tag protection and exact read-back comparison. |
| vStorage bucket delete | Use the [bucket wire rule](storage-api.md#bucket-writes) for the exact project, region and bucket. The HTTP 200 envelope proves absence only with exact `success: false`, numeric `code: 404` and a screened, consistent error shape. Success data cannot contradict the absence. Use route-specific proof for the detail and any DELETE response interpreted as absence. A plain HTTP 404 or an alias for `code` cannot stand in for that envelope. Retain evidenced code `-1` and empty 200 as bounded pending signals during the wait alone. |
| Monitor toggles, checks, alarms and log projects | Use exact, direct baseline and confirmation reads for toggles and log-project create, trash and purge. Require proof for each purge or trash absence branch, including initial absence lookup. Bind `HistoryAlarmID`, alarm and location IDs when reused, and the check frequency sent as history `interval`. Read alarm definitions and histories under the same scope. An explicit empty alarm reference remains a semantic `NotFound`. Align with [ADR 0003](../adr/0003-toggle-writes.md). |
| Monitor quotas and Synthetic | Supersede the bare quota-read 404 rule in [Monitor quotas](monitor-quotas.md). Use kind-specific absence policy and proof for create guards, reads and deletion confirmation. A proven pending 404 on renewal never triggers create. Keep the [Synthetic lifecycle](monitor-synthetic-lifecycle.md) rule for `v1/synthetic/quota` requiring the exact one-field `message` of `Not found synthetic quota`. Detail and usage 404 cannot prove quota absence. Bind live quota ID, package and capacity to the quote and consumer, and require verified account and principal for the ID-less DELETE. Observer exhaustion clears response-derived output and ledger terms while preserving the write block. |
| IAM and vStorage management | IAM identity, action catalog, membership, attachment, user and policy reads use strict private decision shapes before a guard writes. Bind discovered attachment and scope values on follow-up requests. vStorage project region and catalog reads use the same mode and bind region IDs on later paths, query or headers. |
| Project and pricing discovery | Preserve configured versus discovered project provenance across the core cache. Bind discovered project, user, region, zone, and option IDs and derived quote terms whenever reused. Pricing shares the observer instead of its separate sent-token accumulator and preserves its existing request budget and partial-result policy. |
| Server-group inventory and billing | Bind each offset computed from prior server-group pages, after current bounds and overflow checks. Bind the account ID from the billing account read to `portal-user-id` and bind response-derived settings reused by auto-renew. Apply the same rule to request bodies reconstructed from replies. |
| Secret-file compensating deletes | CLI cleanup for SSH keys, IAM service accounts and managed S3 keys requires proof before accepting a 404 as successful cleanup. Keep an independently verified service-specific already-deleted signal such as managed S3 key code `114`. An unproven 404 reports unconfirmed cleanup without another DELETE. |
| S3 DELETE | Align with [object operations](storage-object-operations.md#deleteobject) and [S3 wire evidence](storage-object-operations-api.md#single-object-delete). Keep the separate signed client and its single dispatch. Reuse the proof and observer through the S3 adapter with its 64 KiB error cap. A complete direct empty 404 is `NotFound` without XML. A nonempty 404 needs screened XML with exactly one direct `Error/Code` of `NoSuchKey` or `NoSuchBucket`. An unproven 404 after dispatch returns `ErrObjectDeleteUnconfirmed` with cause `InvalidResponse`. Keep 204 acceptance and send no HEAD or verification requests. |

## Evidence limits

Owner decision: fail closed where a 404 or redirect could make a write look
done, skip a guard, or retarget a write; elsewhere keep today's results. The
exit-code shifts above are accepted only for those paths, because each one
replaces a false success or false absence. Service evidence gaps remain
implementation gates, including any route that lacks an authoritative bounded
absence rule.
