# Decision reads internal API

These internal interfaces implement [decision reads](decision-reads.md).
Services own target semantics and wire evidence. Public APIs stay compatible.

## Request descriptor and target lock

Transport owns these types. Core wraps `DoDecisionJSON` and maps safe errors.

```go
type ProjectScope struct { Product routes.Product; Region, ID string }
type DecisionTarget struct {
    Product routes.Product
    Action, ResourceID, Region string
    ParentIDs []string
    Project ProjectScope
}
type DecisionRequest struct {
    Route DecisionRouteID
    Method, URL string
    Target DecisionTarget
    Schema jsonresponse.ExactSchema
    Selectors []SlotValue
    SourceSlots []SourceSlot
    Sources []SourceBinding
    ReplyFields []ReplyField
    Guard, Pin *TargetLock
    AbsenceRule, RefusalRule string
    BeforeProbe func(context.Context) error
}
type DecisionEvidence struct { /* private */ }
type TargetLock struct { /* private */ }
func (*Client) DoDecisionJSON(context.Context, Request, any) (DecisionEvidence, error)
func BindTarget(context.Context, []DecisionEvidence, DecisionRequest) (*TargetLock, error)
type InventoryScan struct { /* private */ }
func VerifyInventoryScan(context.Context, []DecisionEvidence, [][]string) (InventoryScan, error)
func (*TargetLock) BindCreatedID(ctx context.Context, acceptance DecisionEvidence, baseline, after InventoryScan, source Source) (string, error)
func (*Client) CheckLockCredential(ctx context.Context, operation string, lock *TargetLock) error
```

`Pin` keeps a read whose target differs from the lock's, such as a
child-list confirmation, on the lock's bearer: before every send, including
the resend after a 401 refresh, a different bearer refuses with sticky
`ErrDecisionRevoked`. `Guard` requests get the same refusal.
`CheckLockCredential` applies that test without sending.

Use `core.Scoped` and `DoDecisionJSON`; legacy entry points refuse descriptors.
Pin method, scheme, authority, `Host`, escaped path, raw query, empty-query
bit, and scope headers and JSON fields. Check both actual request and reply
association, including credential. Disable cookies, redirects, replay below
the SDK, and caller auth headers. [Dispatch][send]

`BindTarget` requires live preflight receipts with the same scope, target and
identity. Inherit their policy and freeze the write, selectors, retry flags,
source slots and bindings. Check `NeedsGuard` and the lock at every handoff.
Writes and waits match the lock's policy. Waits pin target, route and selectors.

For server-assigned IDs, freeze empty `ResourceID` and allowed baseline
receipts. The service validates completeness, filters and predicates.
`BindCreatedID` checks the acceptance from this lock's own attempt and the
ID source from that reply or a later matched inventory per `CreateRule`.
Under the scope lock check identity, parents, region and project and bind
the wait ID once.

- An absence preflight uses its route's proof. Reply IDs use the acceptance.
- Private Endpoint requires a complete same-scope baseline with no exact
  name in the VPC. Bind the acceptance's matched name and ID new to the
  baseline. Confirm that ID and the required fields. [Endpoint][endpoint]
- NAT requires a complete baseline. Bind the ID from the complete inventory
  after acceptance only for exactly one new exact-name match in the VPC,
  project, region and package. Preserve the catalog AZ and billing checks.
  An uncertain order permits read-only recovery. [NAT][nat]

`VerifyInventoryScan(ctx, pages, ids)` returns an `InventoryScan` for one
complete inventory scan. The service adapter calls it once, after checking
the scan's paging and totals, with every page receipt and its row IDs (one
route and scope, distinct URLs, at most `MaxPages` pages and `MaxRows` IDs
each, IDs at most 1 KiB and rescreened). `BindCreatedID` compares the
baseline and after scans; only the adapter can prove a scan is complete.

Test guard/flag drift, incomplete inventory, ambiguous IDs and repeat binding.

## Identity continuity

```go
type DecisionRouteID string
type IdentityPolicy uint8
const ( VerifyPrincipal IdentityPolicy = iota; SameCredential; ExactAPIKey; PublicDecision; SignedS3 )
type DecisionRoute struct {
    Match func(DecisionTarget, *http.Request) bool
    Policy IdentityPolicy
    ProjectNamespace routes.Product
    Probes []ProbeKind
    NeedsGuard, Once, Idempotent, SideEffectFree bool
    EmptySuccess, OpaqueSuccess []int
    MaxPages, MaxRows int
    Absence *AbsenceRule
    Refusal *RefusalRule
    Create *CreateRule
}
type CreateRule struct {
    Baseline, IDRoutes []DecisionRouteID
    RequireAbsence, IDFromInventory bool
}
type Principal struct { Authority, UserType, UserID string; AccountID int64 }
type VerifiedIdentity struct {
    Principal Principal
    Project ProjectScope
    ProjectUserID, ProjectRow int
}
type ProbeKind uint8
const ( CallerProbe ProbeKind = iota + 1; ProjectProbe )
type IdentityProbe struct { /* private */ }
func (*IdentityProbe) Read(context.Context, ProbeKind, any) (DecisionEvidence, error)
type IdentityVerifier func(context.Context, *IdentityProbe, Principal, ProjectScope) (VerifiedIdentity, DecisionEvidence, error)
func (*Client) ResolveDecisionIdentity(context.Context, Request) (VerifiedIdentity, DecisionEvidence, error)
```

Core installs `Config.DecisionRoutes map[DecisionRouteID]DecisionRoute` and
`Config.VerifyIdentity IdentityVerifier`. Match the row before token selection.
Refuse URL user info and unsupported auth or resource overrides. At every
handoff match `Request.Once`, `Idempotent` and `SideEffectFree`. Use the row
method and flags for retries and mutation accounting. VKS DELETE sets `Once`.
`EmptySuccess` lists the statuses that may succeed with no body; a request's
`AllowEmptyBody` must match it, and a bodyless reply on any other status or
route is `InvalidResponse`. Its receipt carries the route, target and status
only, so it can accept a write but never supply an ID or a source.
`OpaqueSuccess` lists the statuses whose body is read within the cap and
screened but never decoded; the request takes no output value, and the
receipt is unprojected and never a preflight. Only `NeedsGuard` rows may set
it, without overlapping `EmptySuccess`, for writes whose success body is
unrecorded. `Refusal *RefusalRule` classifies a screened 4xx body of an
evidenced provider refusal into a closed `RefusalClass` (`InUse`, `Busy`,
`Conflict`); the request names the rule, and transport returns a typed
`*DecisionRefusal` with status and class only. Other non-2xx replies stay
body-less errors.

`ParentIDs` holds the validated path IDs other than the project and the
resource, in URL order from left to right; a region UUID in the path is the
first parent. Paged inventories pin the whole raw query, one receipt per
page. Each service batch adds its own rows with their wire evidence; a route
without a row refuses.

| Resource method and path | Identity | Probes |
|-|-|-|
| vServer GET `v1/projects` | Principal | Caller, Project |
| vServer GET/DELETE `v2/{project}/volumes/{id}` and `servers/{id}` | Principal | Caller, Project |
| vServer GET/DELETE `v2/{project}/networks/{id}`, `route-table/{id}` | Principal | Caller, Project |
| vLB GET/DELETE `v2/{project}/loadBalancers/{id}`, `listeners/{id}`, `pools/{id}`; GET its `listeners` and `pools` | Principal | Caller, Project |
| vDB GET `vdb-relational/v1/database-instances/id/{id}` and its delete POST | Principal | Caller |
| GLB GET/DELETE `v1/global-load-balancers/{id}`, GET/DELETE its pools and listeners, GET its pool, group and listener lists | Principal | Caller |
| Monitor GET/DELETE `billing-api/v1/{synthetic,email,sms}/quota` | Principal | Caller |
| VKS GET/DELETE `v1/clusters/{id}` | Same credential | Caller |

Absence rules follow the [evidence](decision-reads-evidence.md): vServer and
vLB detail use one `message`-only 404 rule that names the requested ID, vDB
its exact error envelope, GLB parent the `global_load_balancer_not_found`
code with a JSON media type, and VKS an empty 404. Child rows carry no
absence rule; child deletes settle from the complete parent list.

Match exact paths, query and selectors against default endpoints. Require
DELETE guards and VKS default IAM-user auth. Unlisted routes refuse.
CDN and public rows omit bearer probes. [VKS][vks] [Synthetic][synthetic]

`IdentityProbe.Read` builds one exchange per permitted probe. `CallerProbe`
is default Dashboard `GET /accounts-api/v1/auth/userinfo`, cap 256 KiB.
Require nonblank string `userId`, positive `int64 accountId` and evidenced
`userType` (`iam-user`, `root-user`, `user-sa`). Use the Accounts authority.
`ProjectProbe` is default regional vServer `GET v1/projects`. Both omit
query and scope headers. Match the project to the target, keep its `userId`
as a request value. [IAM evidence][iam] [Project fixture][projects]

IAM login returns `accessToken`, `expiresIn` and optional `refreshToken`.
Service accounts return `access_token`, optional `token_type`, `expires_in`.
Token sources return bearer and expiry; disk adds `obtainedAt`. These fields,
login names, cache keys and token claims supply no identity proof. Static and
custom bearers require an evidenced route/probe pair. [Login][login] [SA][sa]
[Cache][cache]

Admit the selected bearer before I/O. Probe with those exact bytes once per
exchange, with no provider lookup, refresh, redirect, capture or recursion.
Pass a zero `Principal` to verify the caller, compare it with the scope's
first principal, then pass the verified principal to resolve the project.
Memoize by exact bearer and project within the scope. Pin verified bytes
through handoff. `SameCredential` refuses a replacement before probing.
`ResolveDecisionIdentity` uses the project row without a second resource GET.

Outside locks, `BeforeProbe` charges each physical probe to the caller's
budget. `Session.BeforeDecisionProbe(context.Context) error` calls
`Preflight(1)`, reserves one request and uses `BeforeAttempt` pacing.
Probes share the caller's deadline. On screened 401 the outer call may use
its single shared 401 budget to `invalidateAndRefresh`, admit and reverify.
Pinned guards refuse replacement. `Once` forbids resource replay. Final
401/403 keep safe auth/permission errors. Invalid probe evidence, including
404, gives `InvalidResponse`. [Discovery][budget]

Take retained attempt locks before the scope lock. Run acquisition and probes
outside project and scope locks. Under `CredentialScope.mu`, authorize and
record each handoff, then unlock before I/O. A verified identity mismatch
sets sticky `ErrDecisionRevoked`. Under `SameCredential`, any change of the
selected bearer bytes sets it under the same lock, before any probe, even
when the new bearer belongs to the same principal. Check revocation before dispatch, receipt
publication, proof use and cache commit. Join scoped work before finalizing.
`WithFinalSnapshot` carries revocation to `FinalizeSnapshot`, which clears
derived output and returns `InvalidResponse` or, after possible mutation,
`NotSettled` with that cause. Preserve retained write blocks. [Observer][observer]

Test auth paths, probe budget and 401/404, foreign routes and VKS rotation.
Race a valid confirmation with a mismatched principal. A later confirmation
cannot publish; an earlier receipt cannot settle after revocation. For VKS,
rotate to a same-principal bearer while a confirmation is in flight and
require `ErrNotSettled` with `Deleted=false`.

## Absence proof

```go
type AbsenceMatch uint8
const ( NoAbsence AbsenceMatch = iota; AbsenceCandidate; Absent; CorroboratesAbsence )
type AbsenceRule struct {
    Name string
    Match func(status int, contentType string, body []byte, target DecisionTarget) AbsenceMatch
}
type AbsenceProof struct { /* private */ }
func (*AbsenceProof) Error() string
func (*AbsenceProof) Kind() AbsenceMatch
func (*AbsenceProof) Matches(context.Context, DecisionRequest, AbsenceMatch) bool
```

Projection or declared bodyless success returns a receipt and nil error.
Proof returns its receipt and a nonnil `*AbsenceProof` without projection.
Core preserves the type. Use `errors.As`, `Kind` and `Matches`; proof text
is fixed and carries no status or sentinel.

Only transport mints proof after direct, bounded, screened read and close.
Bind it to the live scope, identity, descriptor and rule. Every HTTP 404 is
an absence candidate. CDN detail and vStorage bucket detail and DELETE rows
require their own registered classifier. Transport passes the request's bound
target, so a rule that needs the reply to name the resource checks
`target.ResourceID`. Reject missing or wrong rule names
before sending. Run the row's classifier before decoding success; unproven
candidates return status zero and no provider code. See [wire rules][absence].
The bucket error has closed `success`, `code` and optional string `errorMsg`.
CDN uses `ExactSchema.RequiredNull []string` to require a present exact null.

`core.DecisionNotFound(context.Context, string, transport.DecisionRequest,
*transport.AbsenceProof) error` requires an `Absent` match for `NotFound`/4.
Decision refusal gives nonretryable `InvalidResponse`/1. After a possible
mutation, retain `ErrNotSettled` with that cause/1 or the service-specific
outcome. Preserve `ErrCredentialLimit`, cancellation and accurate `NotSent`.
A CDN 401 diagnostic with invalid evidence keeps the original 401.
[Public outcomes][outcomes]

```go
type SigV4Credential struct { Region, AccessKeyID, SecretAccessKey string }
type SigV4Signer func(*http.Request, SigV4Credential)
func DoSignedDecision(context.Context, *http.Client, Request, SigV4Credential, SigV4Signer) (http.Header, error)
```

`SignedS3` pins ObjectClient's built-in region, exact DELETE and key pair.
Admit the pair and pass it to `signObjectRequest`. Check the signed route,
access key, region and `s3` scope. Proof binds pair and target. Send once
with a 64 KiB proof cap. HTTP 204 keeps filtered metadata. Proven 404 is
`NotFound`/4. Unproven 404 after handoff is `ErrObjectDeleteUnconfirmed`
with cause `InvalidResponse`/1. Exclude HEAD.

Test missing/wrong classifiers, ignored proof, wrong signer, 204 metadata,
cap and cap+1, failed read or close, reflection and lookalike responses.

`DecisionRequest.Missing` is `FailClosed` by default. `ReportNotFound` marks
a read whose only role is to report a missing target: an unproven 404 there
returns `NotFound` (exit 4), and its receipt is never absence proof or a
preflight. Exact mode refuses `,string` projections. Decision requests refuse
`Host` and `Content-Length` in header maps and an opaque URL.

## Derived request values

```go
type SlotKind uint8
const ( PathSegment SlotKind = iota + 1; QueryValue; HeaderValue; JSONValue; JSONKey )
type RequestSlot struct { Kind SlotKind; Name string }
type SlotValue struct { Slot RequestSlot; Value string; Absent bool }
type ReplyField struct { Pointer string; Key, ArrayLength bool }
type SourceInput struct { Read DecisionRead; Receipt ReceiptID; Field ReplyField }
type ReceiptID struct { /* private; unique per published DecisionEvidence */ }
func (DecisionEvidence) ID() ReceiptID
func (DecisionEvidence) Read() DecisionRead
type DecisionRead struct {
    Route DecisionRouteID; Target DecisionTarget
    URL string; Selectors []SlotValue
}
type SourceSlot struct { Slot RequestSlot; Inputs []SourceInput }
type Source struct { /* private */ }
type SourceBinding struct { /* private */ }
type SourceTransform func(values []string) (string, error)
func SelectSource(context.Context, DecisionEvidence, ReplyField) (Source, error)
func BindSource(context.Context, SourceSlot, []Source, SourceTransform) (SourceBinding, error)
func (SourceBinding) Value() string
```

Retain exact raw and decoded consumed fields under `ReplyFields`. A declared
`*` array element permits selecting a concrete index after decoding. The
service validates the matched row or tag, then calls `SelectSource` with its
exact pointer. `ArrayLength` selects the count. `Key` selects the member name.
The pointer must name a field the request's `ExactSchema` declares as
consumed; an ignored extension or undeclared member is refused.

The builder declares each slot's expected `DecisionRead`, field and the
`ReceiptID` of the read it means, so a baseline and a later re-read of the
same URL stay distinct. Include the exact URL query and any page selectors
in headers or body. `BindSource` checks ordered inputs against those exact
receipts, including scope and identity,
then freezes the pure transform's result from canonical scalar JSON inputs.
`Value()` yields typed JSON for JSON slots and decoded text elsewhere.
Page three binds the checked sum from distinct page-one and page-two reads.
Bound the source list by the `MaxPages` and `MaxRows` of each input's route
row, which `BindSource` reads through the scope, and by 1 MiB of retained raw
source bytes per scope. A zero limit allows one page and no accumulation. A
numeric source is plain decimal text of at most 64 characters with no
exponent; any other form is refused.
[Paging][paging]

Under the handoff lock, require one binding per declared slot with the
same ordered provenance. Match scope, identity and actual wire values. Names
are full escaped path segment indices from zero, query/header names, or
RFC 6901 pointers. Match JSON types and decoded values, reject duplicates,
and screen raw, decoded and canonical decimal forms against the snapshot.
Exclude auth slots. Test swaps, missing slots, rotated credentials, array
sums, preserved PUT keys and values, and a baseline receipt offered where
the re-read of the same URL is required.

## Project provenance cache

```go
type DecisionProject struct {
    Value Project
    IDSource, UserIDSource transport.Source
    IDInput, UserIDInput transport.SourceInput
}
func (*Client) RequireDecisionProject(context.Context, bool, func(context.Context) error) (DecisionProject, error)
```

Core stores `Client.decisionProject *decisionProjectEntry` under `projectMu`.
The entry holds `value Project` (`ID`, `Region`, `UserID`), `configured bool`,
`principal transport.Principal` and `scope transport.ProjectScope`. Snapshot
it and release `projectMu` before `ResolveDecisionIdentity`, including cache
hits. Forward the budget hook as `BeforeProbe`. Require the configured or
unique regional row in a complete exact `projects` array. Reject paging,
duplicate IDs and wrong-region matches. Missing region inherits the
endpoint's region. `ProjectRow` indexes the receipt. Return scoped sources
for discovered IDs and requested positive `userId` values.

At commit take `projectMu` then the scope lock. Recheck context, binding and
screening. Compare the entry pointer with the snapshot before replacing or
invalidating it. A concurrent replacement skips the cache write and the
caller uses only its own verified projection. Changed identity, region,
project, row or failed membership invalidates the matching entry. An active
chain refuses changes to its bound project or values. Legacy entries require
a decision re-read. Retain the configured selector. Store values and
provenance only. Test provider reentry through `ProjectID`, concurrent commit,
legacy hits, cancellation, wrong region and rotated credentials. [Cache][project]

[send]: ../../internal/transport/transport.go
[vks]: vks-create.md
[synthetic]: monitor-synthetic-lifecycle.md#delete
[iam]: iam-writes-api.md#bodies-and-responses
[projects]: ../../testdata/project/list_projects.json
[login]: ../../internal/iamuser/login.go
[sa]: service-account-auth-api.md#recorded-live-results
[cache]: ../../internal/tokencache/cache.go
[budget]: ../../internal/discovery/session.go
[observer]: ../../internal/transport/credential_scope.go
[absence]: decision-reads.md#site-changes-and-design-precedence
[endpoint]: endpoint-create.md#quote-and-create
[nat]: network-writes-nat.md#identity-and-payment
[outcomes]: decision-reads.md#public-outcomes
[paging]: ../../compute/inventory.go
[project]: ../../internal/core/project.go
