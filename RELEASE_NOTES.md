# Release Notes

## v1.8.7 - Deletes confirm only on proven absence

- Deleting a compute server, volume, VPC, route table, VKS cluster, vDB
  instance, vLB load balancer, listener or pool, or Global Load Balancer,
  listener or pool first reads the target without redirects or cookies.
  That read fixes the caller, project and resource, and the DELETE and
  every confirmation read stay on them. A caller or credential change ends
  `NotSettled` (exit 1) with `Deleted=false`, and a redirected DELETE is
  refused. A token refresh during a long wait can also end it
  `NotSettled`; rerunning the delete is safe. A DELETE whose only send
  got HTTP 401 is `Unauthorized` (exit 3), since nothing was done.
- A missing target at that first read is `NotFound` (exit 4) only on the
  reply shape observed for a missing resource. Any other 404 is
  `InvalidResponse` (exit 1), and nothing is sent. An unproven DELETE 404
  on a volume is also `InvalidResponse`; before, it was `NotFound`.
- Provider refusals of these DELETEs (VPC still has a subnet, vLB child
  busy or in use) keep their error codes but show a fixed message instead
  of the provider's text; other refusals, such as a route table delete
  refusal, are a plain request error.
- Delete waits report `Deleted=true` only on that observed reply shape.
  Any other 404 or a redirect ends `NotSettled`; before, any 404 settled
  the wait. The vDB create wait still polls through a 404.
- `delete-listener` and `delete-pool` (vLB and GLB) confirm from the
  parent's complete listener or pool list under a parent that is still
  present, and a vLB child in `ERROR` fails at once. GLB `delete-pool` also
  needs a valid group list that omits the pool's group; until the reply
  after a pool delete is captured live, it may end `NotSettled` after the
  pool is gone.
- `DeleteSubnet` skips a network ACL that vanished during its check only
  when a complete ACL re-list omits it; otherwise it refuses with
  `InvalidResponse` before deleting.
- `create-ssh-key`, `create-s3-key`, and `create-service-account` clean up
  after a failed secret-file write and report the cleanup as done only on a
  direct successful DELETE or the service's "already deleted" reply (S3:
  HTTP 200 with code 114). A 404 reports the key as not deleted, or the
  service-account cleanup as unconfirmed. The SSH key, S3 key, and IAM
  service-account DELETEs, and IAM guard reads, refuse redirects.
- Email, SMS, and Synthetic quota deletes verify the caller before and
  after their one DELETE, and confirm only when the quota read, without
  redirects, returns the exact `Not found <kind> quota` reply. Before, any
  404 confirmed an email or SMS delete. A 404 on the DELETE itself is now
  `NotSettled` (exit 1) and is reconciled by a read; it was `NotFound`.
- With an endpoint override, these deletes refuse before sending anything,
  because their reads use only the default endpoints.

## v1.8.6 - One shared credential observer

- Every operation that screens responses for reflected credentials now
  shares one bounded observer (256 values, 1 MiB) that refuses a request
  before it is sent once the limit is reached. Before, monitor quota and
  check-alarm reads sent the request and failed afterwards.
- When the observer is exhausted, response-derived output is cleared and
  the error is `NotSettled` if a write may have been sent, otherwise
  `InvalidResponse`. An exhausted scope never reports a resource as missing.
- Reads that guard or confirm a write no longer capture responses, and
  screened requests are never replayed below the screen and never carry
  cookies. Standalone reads keep `--debug` response capture.

## v1.8.5 - Region UUIDs for auto-renew and accurate guard help

- `storage get-project-auto-renew` and `put-project-auto-renew` accept a
  vStorage region UUID, as their help says. Before, a UUID failed with
  "project region identity conflicts".
- Help and wiki notes for 26 guarded IAM, load balancer, network, volume, and
  container registry commands now name the reads the guard makes and say the
  refusal comes before the write, instead of "before any request". IAM notes
  and GoDoc also name `PrivilegedChange` for protected group members and
  `SelfChange` for service-account callers.
- `pricing estimate` and compute flavor price notes now say shared
  authentication and cache waits observe cancellation.

## v1.8.4 - Errors no longer echo rejected input

- SDK and CLI validation and usage errors name the field or flag and the
  expected form, never the rejected value, so a secret pasted into the
  wrong field does not reach stderr, logs, or CI. This covers about 84 SDK
  validators (including standard-library parse causes), flag and
  `--cli-input-json` errors, `--query` (now "not a valid JMESPath
  expression"), config and credentials file errors, and profile names.
  Error codes and exit codes are unchanged; an unknown flag still names the
  flag, without any value.
- The hidden shell-completion commands are refused with exit 2; the CLI
  never offered shell completion.

## v1.8.3 - Safer input handling and not-found matching

- `--cli-input-json` and `--document-file` refuse a duplicate or
  case-variant key at any depth with `InvalidUsage` (exit 2). Before, Go
  merged a repeated object or array row, so an IAM policy could be sent
  with fields the user did not write.
- JSON output is always valid UTF-8: invalid bytes and lone surrogates in
  API strings print as U+FFFD; valid escapes and numbers are unchanged.
- SSH key and notification channel deletes treat a 400 as already deleted
  only when its message names the whole requested ID; `key-10` no longer
  counts for `key-1`.
- Log project quotes and creates refuse a `GBPerDay` x `RetentionDays` that
  overflows `int` before any price or order request.
- ID, type, and date validation errors, CDN analytics dates, and
  `create-s3-key --service-account-id` no longer echo the rejected value.

## v1.8.2 - NAT inbound rules in HCM

- `network list-nat-inbound-rules` now reads `hcm-3` NATs. HCM rule IDs
  contain `_`, which the earlier ID check refused with `InvalidResponse`.
  IDs must still be non-empty and hold only letters, digits, `-`, and `_`.
- Public NAT create and delete are live-verified in `hcm-3` (HCM03-1C).

## v1.8.1 - NAT create in any enabled HCM zone

- `network create-nat-instance` and `quote-create-nat-instance` no longer
  refuse an enabled availability zone because the VPC picker lists only
  the VPC's home zone. Every HCM VPC reports HCM03-1A there, so HCM03-1B
  and HCM03-1C were wrongly refused. The VPC is still checked by identity
  in the project and region, and the AZ and offer by your catalog.
- `delete-nat-instance` is live-verified in `hcm-3`.

## v1.8.0 - Per-account options and release binaries

- Commands now follow what your own account offers instead of the options
  the maintainer's test account had; each still checks your catalog before
  any order.
  - Storage pricing (`storage list-project-types`, `quote-create-project`,
    `list-storage-prices`, and `pricing estimate`) accepts any vStorage
    region your catalog lists, by name or UUID.
  - Price discovery quotes a zone you select even when the catalog marks it
    disabled, and `compute list-flavor-prices --root-disk-type-id` picks the
    root disk type.
  - Global Load Balancer pool, listener, and member group writes work in any
    region your GLB catalog resolves uniquely.
  - Private endpoint quote and create take `--availability-zone-id`,
    `--category-id`, `--service-id`, and `--package-id` from your catalog;
    the defaults are unchanged. `CreateEndpointInput` and
    `QuoteCreateEndpointInput` gained these fields, so use keyed struct
    literals.
  - Free Synthetic quota quote, create, renew, and recover use the free
    offer in your catalog instead of only Basic.
- Read your bandwidth package catalog with `network list-bandwidth-packages`.
- Tagged releases now publish CLI binaries for macOS, Linux, and Windows on
  amd64 and arm64, with `SHA256SUMS` and GitHub build provenance
  attestations.

## v1.7.0 - Public NAT create and delete in hcm-3

- `network create-nat-instance` and `delete-nat-instance` now allow
  `hcm-3` as well as `han-1`, with IAM-user login. Each account's own
  catalog decides: the availability zone must be enabled and listed for the
  VPC, or create is refused before purchase. Neither write has been
  live-verified in `hcm-3`.

## v1.6.1 - NAT create no longer reports a stale NAT ID

- When `network create-nat-instance` (SDK `CreateNATInstance`) cannot settle
  because a later inventory read shows an ambiguous match, the partial
  output no longer carries the NAT ID from an earlier read. Do not delete
  by that ID; inspect `list-nat-instances` instead.

## v1.6.0 - vMonitor check response times

- Read an HTTP check's average response time per probe location with
  `monitor list-check-response-times --check-id` (SDK
  `ListCheckResponseTimes`), for up to 24 hours. Pair it with
  `get-check-alarm` to see which location is slow or alarming.

## v1.5.0 - Public NAT detail and inbound rules

- Read one Public NAT with `network get-nat-instance --nat-id` (SDK
  `GetNATInstance`) and its inbound rules with
  `network list-nat-inbound-rules --nat-id` (SDK `ListNATInboundRules`), in
  `hcm-3` and `han-1`. Unexpected responses fail with no output.

## v1.4.0 - Backup Center and snapshot reads in Hanoi

- `backup` reads (`list-backends`, `list-policies`, `get-policy`) and
  volume snapshot reads (`list-snapshot-backends`, `list-snapshot-policies`)
  now work in `han-1` as well as `hcm-3`. In `han-1`, the snapshot backend
  is named `HAN-01`.
- These list reads now refuse a response that repeats the sent credential,
  as `get-policy` already did.

## v1.3.0 - vMonitor dashboard reads

- List and read vMonitor dashboards with `monitor list-dashboards` and
  `monitor get-dashboard` (SDK `ListDashboards`, `GetDashboard`). Custom
  dashboards are the default; `--system` lists the dashboards GreenNode
  generates for each resource. Widgets are not returned, and there is no
  delete command.

## v1.2.1 - Create-server refusal hint

- When GreenNode refuses `compute create-server` (SDK `CreateServer`) with
  HTTP 400, the error now adds a hint: a disk type may not be offered in
  the zone, and `volume list-volume-types --zone-id` lists the zone's
  types. Nothing else about the request or the error changes.

## v1.2.0 - Backup Center policy detail

- Read a Backup Center policy in `hcm-3` with `backup.GetPolicy` or
  `vngcloud backup get-policy --policy-id`. The command uses the same
  policy fields as the list and never changes a backup schedule.

## v1.1.0 - vMonitor check notification flags

- Set per-state notification channels directly on `monitor create-check`
  and `update-check`. `pricing get-quote --help` points to vMonitor's
  product-specific quotes.

## v1.0.1 - README for the stable release

- The README states the semantic versioning promise and lists the supported
  resource creates, including credit-paid creates and their `--max-price` or
  `--yes` guards. No code change.

## v1.0.0 - First stable release

The SDK and CLI cover AWS CLI-style reads and creates for GreenNode, including
credit-paid creates for VKS, GLB (bare, TCP pool and listener), vDB MySQL, and
private endpoints. Public SDK names, types and fields, CLI flags, query keys,
and exit codes are now stable; a breaking change needs a new major version.
Site-to-site VPN and CDN Web Accelerator creates are out of scope.

- Unconfirmed writes now exit 1 even when confirmation returns 401 or 404;
  reconcile inventory and billing before another mutation.

- Add shared `vngcloud.ErrNotSettled` and `vngcloud.ErrFailed` identities; existing service names remain aliases.

- `volume get-default-volume-type` (SDK `GetDefaultVolumeType`) now requires
  `--zone-id` (`ZoneID`). Without it the API used the region's first zone,
  which is disabled in `hcm-3` and returned 404.
- `network list-nat-instances` no longer fails with `invalid regions
  envelope` in `hcm-3` and `han-1`; it ignores region fields it does not use.
- Document `compute list-flavors` flavor zones and the provider's internal
  zone UUID in `ZoneID`. When the API omits `ZoneID`, it falls back to the
  input `ZoneID`, which is empty when only `FlavorZoneID` is supplied.
- Discover the project for the resolved region when a profile's project ID belongs to a different configured region.

## v0.103.0 - Private endpoint create

- Add `network quote-create-endpoint`, `create-endpoint`, and
  `delete-endpoint` (SDK `QuoteCreateEndpoint`, `CreateEndpoint`,
  `DeleteEndpoint`) for one vStorage Standard endpoint in `hcm-3` on an
  existing HCM03-1C subnet. Create takes a fresh quote, needs `--yes` and
  `--max-price`, requests auto-renew off, and sends once; it reports no
  renewal or billing status. Delete refuses an endpoint with an attached
  resource or domain and promises no refund. See
  [Private endpoints](docs/wiki/Network-Endpoints.md). A recorded run
  debited the 712,400 VND monthly quote at create, reached `ACTIVE` in about
  3 minutes, and deleted in about 30 seconds.

## v0.102.0 - Global Load Balancer TCP pool and listener

- Add `globalloadbalancer create-pool`, `create-listener`, `delete-listener`,
  and `delete-pool` for an existing Layer 4 load
  balancer: one TCP pool with one private vServer backend, then one TCP
  listener limited to explicit IPv4 CIDRs from `/8` through `/32`. Every write
  needs `--yes` and is sent once. A create succeeds only on exact read-back,
  and an unconfirmed write returns `NotSettled` with the IDs. No quote is
  available; GreenNode bills child usage under the account's terms, and
  deleting does not promise a refund. Delete the listener first, then the pool;
  deleting the pool also removes its member group and backend row, never the
  vServer. A recorded `hcm-3` run created the pool in about 145 seconds and
  the listener in about 23, and no child create or delete changed the
  account balance.

## v0.101.0 - vDB MySQL instance create

- Add `database create-database-instance` and `delete-database-instance` for
  a private, single-node MySQL 8.0 instance with backups off, paid from
  credits with no price check (a flavor's `monthlyCost` is a catalog
  estimate). Create needs `--yes` and a `--password-file`; both writes send
  once and report `NotSettled` with the ID when unconfirmed. A recorded
  `db.s1-highcpu-2x2` run with 20 GB debited about 659,660 VND, reached
  `ACTIVE` in about 3 minutes, and deleting it refunded all but 15 VND.

## v0.100.0 - Private VKS cluster create

- Add `vks create-cluster` and `delete-cluster` for a private cluster with
  one private node group, paid from credits with auto-renew off. A recorded
  one-node run debited about 2,137,000 VND, reached `ACTIVE` in about 4
  minutes, and deleting it refunded all but 345 VND.

Older releases are in [docs/release-notes-archive-v0.99.md](docs/release-notes-archive-v0.99.md).
