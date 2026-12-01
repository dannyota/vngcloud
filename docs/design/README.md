# Design

Intended design for the SDK and CLI. A design is approved by the owner before
code starts. Decisions with lasting trade-offs also get an
[ADR](../adr/README.md).

| Design | Status |
|-|-|
| [SDK and CLI](sdk-and-cli.md) | Approved |
| [Decision reads](decision-reads.md) | Accepted. [Internal API](decision-reads-api.md) |
| [Decision reads absence evidence](decision-reads-evidence.md) | Evidence |
| [CLI](cli.md) | Approved |
| [CLI release binaries](release-binaries.md) | Proposed |
| [Billing and pricing](billing.md) | Approved |
| [Billing history][history] | Decisions accepted; implementation gated |
| [CDN IP ranges](cdn.md) | Approved |
| [vCDN API](cdn-api.md) | Accepted |
| [vCDN CLI and releases](cdn-cli.md) | Accepted |
| [vCDN writes](cdn-writes.md) | Accepted |
| [vMonitor](monitor.md) | Accepted |
| [vMonitor Alerts](monitor-alerts.md) | Accepted |
| [vMonitor Log Alarms](monitor-log-alarms.md) | Accepted |
| [vMonitor dashboards and quota quotes](monitor-console-reads.md) | Accepted for dashboard reads; resize quote, per-run results, dashboard delete, and channel test send held |
| [vMonitor check response times](monitor-check-response-times.md) | Accepted |
| [vMonitor state and quotas](monitor-quotas.md) | Accepted coverage; [catalog/status/recovery/renewal](monitor-quota-coverage.md); proposed [class packages/create/delete/ensure](monitor-synthetic-lifecycle.md); per-operation evidence limits |
| [vDNS](dns.md) | Accepted |
| [vStorage](storage.md) | Accepted |
| [vStorage workload access](storage-workload-access.md) | Existing-command guidance; new endpoint contracts remain proposed |
| [vStorage object transfers](storage-objects.md) | Implemented; native SDK and CLI PUT/GET; HAN02 create-only PUT gated |
| [Object operations][object-ops] | ListObjects, HeadObject, DeleteObject, and CopyObject implemented |
| [vStorage projects](storage-projects.md) | Accepted |
| [Prepaid resource auto-renew](auto-renew.md) | Accepted |
| [CLI reads](cli-reads.md) | Accepted |
| [Wire model evidence](wire-model-evidence.md) | Evidence index; limits per model |
| [vServer free writes](vserver-writes.md) | Accepted |
| [Free writes survey](free-writes-survey.md) | Accepted |
| [vServer network writes](vserver-network-writes.md) | Accepted |
| [vLB certificates](lb-certificates.md) | Accepted |
| [vCR writes](vcr-writes.md) | Accepted |
| [vLB writes](lb-writes.md) | Accepted |
| [vServer paid writes](vserver-paid-writes.md) | Accepted |
| [vServer resize](vserver-paid-writes-resize.md) | Accepted signed-credit rules, evidence, and threat checks |
| [vServer floating IPs][floating] | Decisions accepted; free read, gated public create and existing-IP management; auto-allocation deferred |
| [IAM writes](iam-writes.md) | Accepted |
| [IAM users](iam-users.md) | Accepted; base operations implemented |
| [IAM user administration][user-admin] | Reset and Google MFA implemented; [evidence and limits][mfa-gate] |
| [vServer network writes 2](vserver-network-writes-2.md) | Accepted |
| [CLI usability](cli-usability.md) | Accepted |
| [Encrypted volumes](encrypted-volumes.md) | Accepted |
| [VKS reads](vks.md) | Accepted for the first release |
| [Server service reads](server-services.md) | Accepted for snapshot policy reads |
| [Backup Center reads](backup-services.md) | Accepted for the first release |
| [vNetwork NAT and VPN reads](network-services.md) | Accepted |
| [NAT detail and inbound rules](network-nat-reads.md) | Accepted for reads in the NAT list regions, observed in `han-1`; endpoint renewal held; [parity inventory](network-parity-inventory.md) only |
| [Public NAT and VPN writes](network-writes.md) | Accepted; Public NAT is implemented in `han-1` and `hcm-3`, live-verified in `han-1` ([HCM run open](network-nat-hcm-checks.md)); VPN writes remain evidence-gated |
| [Private endpoint lifecycle](network-endpoints.md) | Proposed; API, billing, DNS, and ownership gates remain open |
| [Database inventory](database-services.md) | Draft |
| [Pricing and options discovery](pricing-discovery.md) | Accepted |
| [vServer bandwidth packages](bandwidth-packages.md) | Proposed, pending catalog probes |
| [Setup cost estimate](cost-estimate.md) | Accepted and implemented for SDK and CLI |
| [Service-account authentication](service-account-auth.md) | Accepted and implemented for SDK login, configuration, cache, and CLI |

Service-account login, configuration, cache, and CLI support are implemented.
[Recorded evidence][sa-evidence] establishes the fixed-host exchange and the
tested security-group scope, not server discovery. Server scope, other
services and regions, token expiry behavior, and deletion revocation retain
their [evidence gates][sa-gates].
Approval grants no live-run or policy authority.

[sa-evidence]: service-account-auth-api.md#recorded-live-results
[sa-gates]: service-account-auth-api.md#open-evidence
[object-ops]: storage-object-operations.md

[user-admin]: iam-users-admin.md
[mfa-gate]: iam-users-admin-api.md#probes

[floating]: vserver-floating-ips.md#releases

[history]: billing-history.md#owner-decisions

Billing history covers wallet transactions, payments, and a spend summary.
Its [API evidence gates](billing-history-api.md#open-evidence) and independent
design review remain required before implementation.
