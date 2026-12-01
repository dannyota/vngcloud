# Release Notes Archive, v0.93.1 to v0.99.0

Releases before the ones in [RELEASE_NOTES.md](../RELEASE_NOTES.md).

## v0.99.0 - Global Load Balancer create

- Add `globalloadbalancer create-load-balancer` and `delete-load-balancer`
  for a bare Layer 4 load balancer, paid from credits. Create holds a
  three-day forecast of credits (176,000 VND for `GNLB_4000` in a recorded
  run, shown as `CashHolding`); deleting did not release the hold within
  minutes. Listener and pool creation follow in a later release.

## v0.98.0 - Core, storage, SDK input, and CLI hardening

- Harden compute, network, and portal identity, credential, inventory,
  replay, and wait guards. Server-group inputs rename `Page`/`Size` to
  `Offset`/`Limit`; migrate CLI flags to `--offset`/`--limit` and JSON input
  keys accordingly. Aggregates require complete parent and child inventories;
  route operations retain credential history and reject unsafe output. Invalid
  ACL associations block subnet deletion. NAT errors retain safe causes and
  uncertain reboot recovery uses reads.
- Harden billing and pricing responses: withhold credential echoes, reject
  malformed data and inexact amounts, and retain observed error statuses.
  Budget writes cap replies at 8 MiB and send once; budgets and quotes refuse
  redirects. Reconcile unconfirmed budget changes before retrying.
- Send bucket deletes once and require stopped writers. Reject ambiguous
  project-bucket lists, reflected S3 secrets, and missing or mismatched volume
  state. Complete snapshot pagination, enforce wait deadlines, and allow
  discovery waiters to cancel independently. Key recovery requires proven
  ownership. Reject explicit null pagination and retain definite bucket
  refusals, including NotFound exit 4. SDK fields and CLI flags stay compatible.
- Breaking: `IAMUserAuth.Password` and `SecretTOTP.Secret` now use
  `vngcloud.Secret`; wrap string variables with `vngcloud.Secret(value)`.
  IAM options snapshot credentials and known TOTP seeds; rebuild configs to
  change identities. Unsafe regions, cache entries, malformed inventories,
  and invalid token lifespans fail closed. Ordinary responses default to
  8 MiB, IAM login replies to 1 MiB, and retained discovery bodies to 32 MiB.
  Shared auth and project waiters cancel independently without changing the
  holder's state. No TOTP step is sent twice: a later login in the same
  30-second step waits for the next one, and only server-rejected logins are
  held for 30 seconds.
- Breaking: resize outputs rename `MonthlyPrice` to `QuotedAdjustment`, the
  signed remaining-term quote; CLI JSON and query keys follow.
  `PutBucketEncryptionInput.Enabled` is a required `*bool`, and nil sends
  nothing. Rename field reads and pass a pointer to the intended boolean.
- Breaking: query failures no longer include result values, ambiguous projects
  report `InvalidConfig`, and ACL rule removal rejects null priority. Use the
  error class instead of parsing query details and provide `--priority 0` or
  JSON `"Priority":0` explicitly when targeting priority zero. Monitor check
  creation now accepts repeatable `--locations` flags.
- Breaking: table output now aligns heterogeneous rows by the union of their
  keys. Tables exceeding 100 columns, 1,000,000 cells, or a projected 64 MiB
  are refused; use `--output json` for larger results and scripts parsing named
  keys instead. Do not rerun a write that succeeded before a rendering refusal.
  DNS `--vpc-ids`, monitor `--locations`, `--in-alarm`, and `--ok` accept
  repeatable values that override JSON. To set an explicit empty list, use
  `--cli-input-json`.
- Serialize config and credentials edits with per-file locks so a concurrent
  edit cannot clear a read-only profile, and write nothing when configure
  input or a lock wait is canceled.
- Runtime `--help` shows the same operation notes as the generated reference,
  including consent, destructive confirmation, ACL priority zero, and the
  pricing estimate resource shape, and marks each flag's type and whether it
  is required.

## v0.97.0 - Pre-1.0 hardening

- Load balancer member writes remerge fresh state after busy refusals and
  never replay ambiguous replacements. Waits enforce deadlines; `NoWait`
  outputs include submitted fields. CDN writes reject missing status or
  mismatched identity in detail responses.
- Harden Monitor order replay, price guards, credential withholding, name
  searches, check concurrency, and waits. Reject ambiguous quote/alarm fields;
  preserve ordinary check data. Error redaction uses `[redacted]`. SDK fields
  and CLI flags stay compatible.
- Harden IAM, registry, DNS, and tag mutation evidence and credential privacy.
  Secret-only registry creates now retain the secret with `ErrUserNotFound`
  and no cleanup ID; missing IAM create IDs retain secrets as uncertain
  output. Paged IAM outputs add nullable `PageNumber`, `PageSize`,
  `TotalItems`, and `TotalPages`; use keyed literals and update queries.
  Unsupported DNS and registry continuation returns an explicit incomplete
  result. Malformed snapshots fail, replacements send once, waits reject
  late success, and TXT confirmation preserves payload case. CLI secret-file
  recovery refuses name-based cleanup and protects issued values through
  guarded cleanup, errors, and saved-file diagnostics; cleanup messages omit
  IDs. For create cleanup use `CreateServiceAccountOutput.CleanupInput()`.
  Use keyed SDK literals and compare public fields explicitly because equality
  includes private state identity. Incomplete registry names refuse creates;
  DNS operation timeouts retain `ErrZoneBusy`.
- Harden developer helpers with private browser capabilities, operation gates
  for live writes, and offline safety checks in CI.
- `pricing.Client.Estimate` returns the caller's context error when its
  deadline ends during a shared lookup, instead of a late result.

## v0.96.0 - Setup cost estimate

- Add SDK `pricing.Client.Estimate` and CLI `pricing estimate` to quote a
  specified setup of servers, separate volumes, public IP products, and
  monthly object storage packages without buying resources.
- Quantities project independent monthly units. Server quotes include their
  root and bundled data disk; separate volumes count once. Prices use VND
  with VAT as returned, without inferred discounts or a price lock.
- Show a known subtotal, a nullable requested total, and cost coverage.
  Usage, unsupported products, and unverified IP costs remain unknown or
  excluded, so the estimate never claims to be a complete bill.
- The CLI accepts a strict JSON setup and supports read-only profiles.
  `--allow-partial` retains surviving results with an error and exit 1;
  deliberate unknown prices can complete successfully.

## v0.95.0 - Floating IP on server create

- `compute create-server --attach-floating-ip` (SDK `CreateServerInput.AttachFloatingIP`)
  asks GreenNode to allocate a floating IP and attach it to the new server's
  primary interface. It is opt-in; without it the create request sends
  `attachFloating: false` and nothing else changes. The SDK waits for the
  address unless `NoWait` is set, and `Server.PublicIP` shows it.
- Before quoting and again right before sending, the SDK reads the named
  security groups and refuses with `ErrOpenLogin` (CLI code `OpenLogin`) when
  TCP 22, 234, 3389, or 3490 is open to `0.0.0.0/0` or `::/0`, or when a rule
  uses an encoding it cannot prove safe, such as ICMP or UDP; the message says
  which. `--allow-open-login` (SDK `AllowOpenLogin`) overrides only that check.
- Pricing: monthly creates in `han-1` and `hcm-3` include the IP in the
  server order. `quote-create-server --attach-floating-ip` uses one server
  quote and a zero-price `FLOATING IP` line there. Every other region quotes
  the server and Elastic IP and sums them for totals, `--max-price`, and
  `MonthlyPrice`; the IP line labels a quoted charge with an unconfirmed
  extra create debit. The resolved region selects the path before quoting,
  without a runtime ledger lookup. Direct Elastic IP quotes are unchanged.
- `network list-all-security-group-rules` shares a bounded credential history
  across nested reads and checks retained output against the completed
  history, withholding credential reflections across token refreshes.
- Server create confirmation now checks the server ID on every read, so a
  failed wait never reports another server.
- Compatibility: `CreateServerInput` gains `AttachFloatingIP` and
  `AllowOpenLogin` before existing fields; positional struct literals stop
  compiling. Use keyed fields.
- The wiki moves price quotes, vServer prices, and discovery metadata to a
  new Price Quotes page.

## v0.94.1 - Go security update and quick starts

- Require Go 1.27.4, which fixes
  [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859). Update the CLI's
  terminal dependencies and CI tool pins. No CLI or SDK API changes.
- Lead the README with read-only CLI and Go SDK quick starts. Link to the
  repository's docs and invite voluntary feedback without adding telemetry.

## v0.94.0 - Billing history

- Add SDK `billing.ListTransactions` and `billing.ListPayments`, plus
  `billing list-transactions` and `billing list-payments`. Dates are inclusive
  in fixed UTC+07:00; an omitted end means today. Both reads support bounded
  complete walks and read-only profiles. Existing billing commands and
  JSON/query roots retain their contracts.
- Incomplete history walks return `ErrHistoryIncomplete` with nil Output;
  the CLI reports `HistoryIncomplete`, exit 1, with no report. Complete
  walks detect coverage changes but do not establish an atomic snapshot.
- JSON, text, and explicit queries can contain account data. Default tables
  omit descriptions and references. Values preserve the API's monetary
  basis; historical VAT normalization and service-account access remain
  unverified. Register both reads in the example and live suite.

## v0.93.3 - Bounded billing reads

- The eight billing reads (`get-cost-overview`, `list-cost-resources`,
  `get-balances`, `list-budgets`, `get-budget`, `get-current-period-cost`,
  `list-budget-thresholds`, and `list-budget-alerts`) now refuse response
  bodies over 8 MiB. An oversized 2xx response returns `InvalidResponse`
  with its HTTP status and no body text; an oversized 4xx or 5xx response
  keeps its status-based error but fails without retry or token refresh.
- Responses within the limit, budget writes, and output shapes are
  unchanged.

## v0.93.2 - Cost explorer overview fix

- `billing get-cost-overview` (SDK `GetCostOverview`) showed every
  breakdown cost as 0 and empty series, because the live API sends
  `value` and `percent` in each breakdown row and groups series by key
  with `x`/`y` points. `Summary.Breakdown[].Cost` now reads `value` and
  gains `Percent`; the new `GroupedSeries` holds one series per group with
  its points. Responses in the old flat shape still fill `Series`.
- The API refuses `--interval hourly` and `--group-by resourceId` with HTTP
  400; the wiki notes this.

## v0.93.1 - Quote response safety

- `pricing get-quote` (SDK `pricing.GetQuote`) and every command that
  quotes before a paid write now refuse a quote response that echoes a
  credential the call sent, raw or JSON-escaped and including a refreshed
  token, before returning a price; the error text never contains it.
  Routine quote responses are no longer passed to `WithResponseCapture`.
- If a credential the call sent could be read as a number, quotes fail
  closed with `InvalidResponse`. Real bearer tokens are long opaque strings,
  so normal use is unaffected.
- A malformed quote response still yields a `*json.SyntaxError` with its
  offset through `errors.As`, without the response text.

Older releases are in [release-notes-archive-v0.93.md](release-notes-archive-v0.93.md).
