# Decision reads absence evidence

These are the observed replies of the GET detail routes that the
[decision reads](decision-reads.md) high-risk paths use, for a resource that
does not exist. The read-only probe
[`TestLiveEvidence404`](../../livetest/live_evidence_404_test.go) produced
them in `hcm-3` with fresh random IDs of each service's shape. It records
status, content type, body size, whether the body repeats the requested ID,
and the JSON keys and kinds; it keeps only short fixed values. Absence rules
in [the internal API](decision-reads-api.md#absence-proof) must match these
shapes exactly; a route that differs gets no proof and fails closed.

| Route | Status | Body |
|-|-|-|
| vServer `GET v2/{project}/servers/{id}` | 404 | JSON `{"message": string}`, 65 to 256 bytes, repeating the requested ID |
| vServer `GET v2/{project}/volumes/{id}` | 404 | Same shape as servers |
| vServer `GET v2/{project}/networks/{id}` | 404 | Same shape as servers |
| vServer `GET v2/{project}/networks/{vpc}/subnets/{id}` | 404 | Same shape, whether or not the VPC exists |
| vServer `GET v2/{project}/route-table/{id}` | 404 | Same shape as servers |
| vLB `GET v2/{project}/loadBalancers/{id}` and its `listeners/{id}` and `pools/{id}` under a missing load balancer | 404 | Same shape as servers |
| vServer `GET v2/{project}/sshKeys/{id}` | 200 | JSON `{"data": null}`, at most 64 bytes |
| vNetwork `GET vnetwork/v1/{zone}/{project}/nats/{id}` | 500 | JSON `{"message": "Internal error", "success": false}`; not absence evidence |
| VKS `GET v1/clusters/{id}` | 404 | Empty body, no content type |
| vDB `GET vdb-relational/v1/database-instances/id/{id}` | 404 | JSON `code` 404, `message` `not_found`, and an `errors` array whose item has `message` `Resource not found`, `fieldError`, `typeError`, and null `action` and `request` |
| GLB `GET v1/global-load-balancers/{id}`, its `global-pools/{id}` and `pool-members/{id}` under a missing parent | 404 | JSON `code` `global_load_balancer_not_found` and a string `error` |
| GLB `GET .../global-listeners/{id}` under a missing parent | 500 | JSON `code` `internal_error` and a string `error` |
| Monitor `GET billing-api/v2/synthetic/{id}/quota-detail` | 404 | JSON `{"message": "Could not find resource quota"}` |
| IAM `GET accounts-api/v1/service-accounts/{id}` | 404 | JSON `errors` array whose item has `code` `NOT_FOUND_SA` and a fixed message |

Consequences for the absence rules:

- vServer and vLB 404s carry only a `message` that repeats the requested ID.
  The rule requires exactly that one key and the whole requested ID as a
  token in it; the message text is otherwise not matched.
- SSH key absence is HTTP 200 with `data: null`, so its route declares an
  envelope rule; a plain 404 there is not evidence.
- NAT detail returns 500 for a missing NAT, so NAT absence comes only from
  complete inventory, as its design requires.
- A GLB listener under a missing parent returns 500 `internal_error`. The
  approved GLB rule still needs the exact child's detail signal under a
  present parent, which was not observed, so GLB child absence stays
  unproven until that capture exists.
- VKS absence is an empty 404 under the same credential.
- Routes whose present-parent variants were not observed (vLB and GLB
  children under an existing parent, route tables with an existing parent
  object) use the missing-parent shape only for the missing-parent case.
- No 404 was observed for S3 key detail (no single-key GET exists) or for
  private endpoint detail (no SDK route); those paths keep inventory or
  fail-closed rules.
