# Decision reads

Status: Proposed, pending design review.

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
- Force `NoRedirect` for every decision read and every request carrying
  derived values. Refuse all 3xx and bypass caller redirect hooks. Keep the
  existing bounded SDK read and quote retries and auth refresh. Keep each
  write's existing send/reconciliation contract, including `Once` where it
  already applies. A caller-supplied `RoundTripper` is a trusted SDK boundary.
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

## Absence evidence

An internal proof value binds a 404 to the request descriptor and its declared
absence rule. Only transport can create that proof after the following checks.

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
   error or 404 from a list, usage, or another route supplies no proof. Where
   current evidence cannot establish a rule, refuse 404 as evidence and keep
   any independent, documented settlement path. Route binding and TLS prove
   the contacted endpoint. Service evidence still defines what its reply means.

Core exposes `NotFound` with `ErrNotFound` for proven absence presented as a
missing result. Internal guard and wait code consumes the proof bound to its
own target. A status, public `IsNotFound`, or `ErrNotFound` from another path
cannot substitute for the proof. Keep `IsNotFound` compatible for ordinary
reads. For an unproven 404 on a decision path, keep the observed status private
and out of the public `APIError.StatusCode`, secondary status return used for
decisions, and wrapped error chain. This prevents status fallback in transport,
core, service adapters and CLI. A service error adapter preserves the safe
classification and sentinel. A decision route cannot accept 404 as ordinary
success to bypass the proof. A service may independently prove absence by
complete, matched inventory or an explicit terminal state where permitted.

Before a write, unproven absence refuses and sends no mutation. Proven absence
of a required target returns `NotFound`. A confirmed-empty prerequisite can
allow a create only under that operation's existing contract. During settlement
of an accepted or possibly sent write, a proven 404 can settle, mean pending,
or corroborate other evidence according to the operation. Unproven 404 ends
that confirmation with `NotSettled`, preserves safe partial state and any open
record, and authorizes no follow-on write or resend. Existing definite HTTP
refusals retain their classification unless their 404 is evaluated as evidence
under this contract. `NoWait` keeps its documented acceptance semantics.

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

On exhaustion return an internal `ErrCredentialLimit` sentinel via `errors.Is`
with `InvalidResponse`, a fixed safe message and `Retryable: false`. Admit the
candidate before recording it as sent, logging the attempt or calling the
resource transport. `NotSent` is true only when no attempt of that request could
have reached the server, so it remains false after an earlier 401. An operation
that already has an accepted or possibly sent mutation returns `NotSettled`
with the safe sentinel in its cause. Replace post-send count checks and error
message comparisons with this shared identity. Reuse existing redaction
primitives and the [security contract](../../instructions/security.md).

## Public outcomes

| Decision outcome | SDK classification and CLI error code | CLI exit |
|-|-|-|
| Redirect, invalid decision decode, unproven 404, unsafe derived source, or observer refusal before any mutation can have reached the service | `InvalidResponse`; observer limit also matches the internal sentinel | 1 |
| Accepted or possibly sent mutation with invalid confirmation or unavailable evidence, including observer refusal during reconciliation | `NotSettled`; matches `ErrNotSettled`; takes precedence over causes | 1 |
| Proven absence reported as a missing required target | `NotFound`; matches `ErrNotFound` | 4 |
| Invalid caller input or an existing guard refusal expressed as `ErrInvalidInput`, such as refusing create because the target is present | `InvalidUsage`; matches `ErrInvalidInput` | 2 |

Keep the existing CLI flags, successful stdout, partial-output fields and
stderr envelope. Preserve operation names and safe messages where they still
apply. The table changes only affected failure classifications and their exit
codes. An unproven 404 moves from exit 4 to 1 when it was reported as missing,
or from exit 0 to 1 when it was accepted as settlement. A proof of
absence can still complete a documented wait with exit 0. Authentication,
permission and cancellation keep their existing behavior outside these proof
and settlement rules. Preserve existing narrower SDK sentinels such as
`ErrStatusUnconfirmed` and `ErrObjectDeleteUnconfirmed` where applicable.
Ensure the outward classification and `ErrorCode` agree with the table.

## Site changes and design precedence

| Site | Decision and behavior |
|-|-|
| Compute and Volume | Server and volume delete waits require exact detail proof or an existing explicit terminal state. Server cleanup requires proof for each attached volume before declaring it gone. Create or attach visibility waits accept only a proven 404 as pending where already permitted. |
| vNetwork | VPC and route-table delete waits require detail proof. An ACL that vanishes during the subnet dependency guard needs exact proof before the guard skips it. Migrate VPC, subnet, ACL, virtual-IP and route visibility waits where 404 currently keeps polling. For route-table PUT, validate both snapshots and bind the echoed route fields and discovered IDs to the full PUT, including unchanged entries. |
| vDNS, vLB, vCR and vDB | Zone and record waits, load balancer/listener/pool/policy waits, repository deletion and database deletion use exact evidence. Pending creation or convergence branches in these services also require proof. The vLB certificate's secondary lookup keeps its existing evidence rule and cannot promote unproven 404. |
| GLB | Align [parent create/delete](glb-create.md) and [child writes](glb-pool.md) with exact decision reads and pre-dispatch rechecks. Supersede the current status-only parent delete wait and child 404 corroboration. The observed child `500 internal_error` remains a separately screened, route-specific corroborating signal. Both child cases require matched parent, complete inventory and expected survivors. |
| Private endpoint and NAT | Align [endpoint create/delete](endpoint-create.md), [endpoint lifecycle](network-endpoints.md), and [NAT writes](network-writes.md) with shared decisions and sources for project, region, VPC, catalog, quote and confirmation. Supersede private transport proof and credential logic. Keep complete scoped list absence and any additional lifecycle evidence required by each design. List 404 supplies no proof. |
| Monitor toggles, checks, alarms and log projects | Use exact, direct baseline and confirmation reads for toggles and log-project create, trash and purge. Require proof for each purge or trash absence branch, including initial absence lookup. Bind `HistoryAlarmID`, alarm and location IDs when reused, and the check frequency sent as history `interval`. Read alarm definitions and histories under the same scope. An explicit empty alarm reference remains a semantic `NotFound`. Align with [ADR 0003](../adr/0003-toggle-writes.md). |
| Monitor quotas and Synthetic | Supersede the bare quota-read 404 rule in [Monitor quotas](monitor-quotas.md). Use kind-specific absence policy and proof for create guards, reads and deletion confirmation. A proven pending 404 on renewal never triggers create. Keep the [Synthetic lifecycle](monitor-synthetic-lifecycle.md) rule for `v1/synthetic/quota` requiring the exact one-field `message` of `Not found synthetic quota`. Detail and usage 404 cannot prove quota absence. Bind live quota ID, package and capacity to the quote and consumer. Move quota and check-alarm accumulation before dispatch. |
| IAM and vStorage management | IAM identity, action catalog, membership, attachment, user and policy reads use strict private decision shapes before a guard writes. Bind discovered attachment and scope values on follow-up requests. vStorage project region and catalog reads use the same mode and bind region IDs on later paths, query or headers. |
| Project and pricing discovery | Preserve configured versus discovered project provenance across the core cache. Bind discovered project, user, region, zone, and option IDs and derived quote terms whenever reused. Pricing shares the observer instead of its separate sent-token accumulator and preserves its existing request budget and partial-result policy. |
| Server-group inventory and billing | Bind each offset computed from prior server-group pages, after current bounds and overflow checks. Bind the account ID from the billing account read to `portal-user-id` and bind response-derived settings reused by auto-renew. Apply the same rule to request bodies reconstructed from replies. |
| Secret-file compensating deletes | CLI cleanup for SSH keys, IAM service accounts and managed S3 keys requires proof before accepting a 404 as successful cleanup. Keep an independently verified service-specific already-deleted signal such as managed S3 key code `114`. An unproven 404 reports unconfirmed cleanup without another DELETE. |
| S3 DELETE | Align with [object operations](storage-object-operations.md#deleteobject) and [S3 wire evidence](storage-object-operations-api.md#single-object-delete). Keep the separate signed client and its single dispatch. Reuse the proof and observer through the S3 adapter with its 64 KiB error cap. A complete direct empty 404 is `NotFound` without XML. A nonempty 404 needs screened XML with exactly one direct `Error/Code` of `NoSuchKey` or `NoSuchBucket`. An unproven 404 after dispatch is `NotSettled`, also matching `ErrObjectDeleteUnconfirmed`. Keep 204 acceptance and send no HEAD or verification requests. |

## Migration and gates

Independent design review precedes code. Each numbered
slice can land after its named gate, focused offline tests, `make check`,
independent review and required exact-commit CI. Use sanitized wire fixtures and
synthetic credentials. Update affected wiki and release behavior in the slice
that changes it. For a 404 policy, quote or route that lacks evidence, use the
existing gated deployment process. Keep the unsupported case fail-closed until
its route policy is evidenced. No new live runs or write permissions follow
from this design. [Verification rules](../../instructions/testing.md)

| Slice | Changes | Focused test and gate |
|-|-|-|
| 1 | Shared observer and pre-attempt admission | Race 256/257 distinct values and exact byte limits, duplicate and empty values, nested scope, and exhausted 401 resend. Gate on no extra dispatch, sentinel survival in core, and accurate `NotSent`. |
| 2 | Decision mode and exact decoder | Same- and foreign-origin 3xx, custom redirect hook, nested and lone case aliases, duplicate or trailing JSON, and normal-mode compatibility. Gate on sanitized successful fixtures plus unchanged ordinary decoding. |
| 3 | 404 proof and derived source binding | Wrong route/scope, exact cap and cap+1, short read or close error, plain/escaped reflection, and distinct before/after outcomes. Exercise bound path, query, header, and JSON fields against refreshed credentials. Gate on public status and sentinel checks and zero dependent sends. |
| 4 | Compute server and Volume paths | Cover unproven 404 for delete and cleanup, explicit terminal status, and proven pending create where supported. Gate on exact route policies and `Deleted` false for uncertain outcomes. |
| 5 | vNetwork VPC/waits and route-table PUT | Reject unproven 404 while deleting, polling or checking a subnet's ACL dependencies; rotate a credential before a PUT containing a retained route. Gate on no accidental settlement, dependency skip or PUT. |
| 6 | vDNS and vLB absence paths | Test 404 corroboration for deletes, pending reads and the certificate lookup with safe and unsafe bodies. Gate on route evidence for each distinct waiter or fallback. |
| 7 | vCR and vDB absence paths | Run create and delete fixtures with complete direct 404, reflected 404 and an over-cap 404. Gate on pending, settlement and refusal remaining distinct. |
| 8 | GLB parent and child | Prove exact parent/child binding and test unsafe 404 with clean collection, valid `500 internal_error` corroboration, and missing survivors. Gate on unchanged corroboration and independent adversarial review. |
| 9 | NAT and endpoint | Test list 404 refusal, complete scoped omission, and reflected scope values after refresh. Gate on the existing per-region write and endpoint ownership/billing evidence. |
| 10 | Monitor toggle and log project | Refuse redirected or case-aliased baseline or confirmation, and fail closed on immediate and settlement purge 404. Gate on toggle no-replay and no unsafely authorized purge. |
| 11 | Monitor check-alarm and response-time fan-out | Refresh before definition/history dispatch and test source IDs and numeric interval. Hit the observation cap before the next handler. Gate on zero dependent sends when unsafe and the existing fan-out limits. |
| 12 | Notification quota and Synthetic lifecycle | Test kind-specific and exact Synthetic absence, refused proxy/detail 404, refreshed quote quantity, and exhausted observer before preparation and after possible acceptance. Gate on ledger retention, no fallback create or resend, and unchanged paid-write controls. |
| 13 | IAM guards and vStorage project management | Refuse same-origin redirection and lone case aliases in private guards and region discovery. Rotate before reusing region headers. Gate on normal inventory fixtures and no guarded mutation on failure. |
| 14 | Core project and pricing discovery | Test cached discovered IDs, option reuse, refreshed quote, request budget and partial results. Gate on source propagation through shared builders, including nested discovery. |
| 15 | Server-group inventory and billing account header | Rotate before noninitial offset and auto-renew dispatch. Gate on pagination invariants, full source binding and successful unchanged request fixtures. |
| 16 | Secret-file compensating deletes | Test proven and unsafe 404 on bounds-limited cleanup, including cleanup after caller cancellation. Gate on no false cleanup report and no extra DELETE. |
| 17 | S3 DELETE and residual observer cutover | Test empty, valid XML, malformed, reflected and over-cap 404; keep bodyless 204. Migrate remaining private observer limits, including floating IP, and audit decision paths for status-only branches. Gate on status/exit goldens, one dispatch, and one observer per migrated operation. |

Owner decision: fail closed. The exit-code shifts above are accepted with
this design because each one replaces a false success or false absence. Service
evidence gaps remain implementation gates, including any route that lacks an
authoritative bounded absence rule.
