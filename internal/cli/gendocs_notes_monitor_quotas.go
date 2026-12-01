package cli

const monitorGetCheckAlarmNote = "Reads the current alarm state and its location states through the " +
	"check's HistoryAlarmID. An empty alarm reference is NotFound (exit 4). An unknown definition can " +
	"return server error 500 (exit 1), rather than NotFound. Status on a check is its ENABLED/DISABLED " +
	"run state; MonitorStatus is its alarm state."

const monitorCheckHistoryNote = "--start and --end are RFC 3339 strings. End defaults to now and Start " +
	"to 24 hours before End. Invalid, empty, or reversed ranges at millisecond precision exit 2 before " +
	"requests. --location-id selects one probe location. Items contains only returned transitions: " +
	"paging and truncation are unknown, and no state at the window start is supplied. Empty Items " +
	"proves neither that no transition occurred nor that an alarm exists. Use get-check-alarm for current state."

const monitorResponseTimesNote = "HTTP checks only. --start and --end are RFC 3339; --end defaults to now and --start to 24 hours before --end. " +
	"The window is at most 24 hours. " +
	"Values are average response times in milliseconds per probe location, in 5-minute buckets for a 24-hour window. " +
	"Use get-check-alarm for location names."

const monitorQuotaUsageNote = "Reads composite usage and freeEmailQuota/freeSmsQuota. UnmodeledKinds " +
	"names nonempty usage arrays whose item shapes are unknown; they contribute no invented totals. " +
	"Alert emails consume Email quota usage, while the synthetic email counter can stay zero. " +
	"Allowances depend on the account and package. See Monitor Quotas."

const monitorNotificationPackagesNote = "--kind accepts Email or SMS, case insensitively. Prices are " +
	"in VND; absent prices print unknown in table/text and null in JSON. A zero-price package is not " +
	"an automatic allowance. Email and SMS quota reads, quotes, and orders are available; SMS usage refuses locally."

const monitorSyntheticQuotaNote = "Reads quota identity, status, expiry, AutoRenew, and package detail. " +
	"Table/text timestamps show UTC and absent prices show unknown; JSON preserves SDK values. " +
	"ChannelLimits preserves null versus explicit zero; legacy integer limits collapse null to zero. Synthetic quota expiry stops checks. " +
	"A missing quota is NotFound; check monitor quota-status --kind synthetic and use monitor create-synthetic-quota for a free quota. " +
	"Auto-renew enable sends once; the observed free Basic quota returned BadRequest (400, exit 1). Disable remains unavailable. Guarded free create, recovery, renewal, and destructive delete are available. See [Monitor Synthetic Quota](Monitor-Synthetic-Quota.md)."

const monitorSyntheticUsageNote = "Reads synthetic usage counters and their descriptions. " +
	"Alert emails consume the Email quota, rather than the synthetic email counter. See Monitor Quotas."

func init() {
	docOpNotes["monitor list-dashboards"] = "Lists custom dashboards by default; --system lists dashboards GreenNode generates per resource. Widgets are not returned; there is no delete command."
	docOpNotes["monitor get-dashboard"] = "Reads one dashboard without widgets. There is no delete command."
	for _, command := range []string{"recover-synthetic-quota", "renew-synthetic-quota"} {
		docExampleOverride["monitor "+command] = "vngcloud monitor get-synthetic-quota"
		docOpNotes["monitor "+command] = "Requires an explicit identity guard and MaxPrice consent through flags or JSON, including zero. " +
			"Eligibility comes from the account's free Synthetic catalog; POC and auto-renew must be off. Only Basic with 10 API tests and one location is live-verified. Catalog and detail supply list prices. " +
			"Sends pay: true once without retries or auth resends; MaxPrice is a local guard, not a server cap. " +
			"Read-only refuses before requests. No --yes or prompt. --query is refused. " +
			"Every outcome prints Sent, Stage, Error, PreviousEndTime, Quota, OrderID, PaymentPending and the operation's confirmation boolean. " +
			"Only same-ID/package ACTIVE read-back with a later expiry confirms. --no-wait leaves an open unconfirmed attempt. " +
			"Uncertainty is NotSettled, exit 1, even over auth or NotFound. Serialize per account/kind and retain a durable pending marker. " +
			"Reconcile with reads and console billing, never blind retries. See [Monitor Synthetic Quota](Monitor-Synthetic-Quota.md#unattended-ci) for the outcome and exit table."
	}
	docExampleOverride["monitor ensure-synthetic-quota"] = "vngcloud monitor ensure-synthetic-quota --max-days-left 7 --max-price 0 --output json"
	docOpNotes["monitor ensure-synthetic-quota"] = "Selects renewal for ACTIVE future expiry or recovery for expired IN-TRASH from one fresh quota/detail read. " +
		"Eligibility comes from the account's free Synthetic catalog; POC and auto-renew must be off. Only Basic with 10 API tests and one location is live-verified. Never creates, deletes, or switches actions on failure. " +
		"--expected-quota-id is optional and checked before skips. --max-days-left defaults to 7, including omitted JSON; explicit zero permits early renewal and its visible 409. " +
		"Explicit --max-price or JSON MaxPrice is required, including zero. pay: true may debit the balance; MaxPrice is a local guard. " +
		"Read-only refuses before requests. No prompt or --yes; --query is refused. Sends once and shares renewal/recovery's lock and ledger. " +
		"Every result includes Sent, Stage, Error, Action (none, renew, recover), PreviousEndTime, Quota, Renewed, Recovered, OrderID, PaymentPending. " +
		"Only read-back confirms the selected action. --no-wait leaves an unconfirmed attempt. A renew-only identity gets Forbidden (exit 1) with Action recover on expired trash. " +
		"Serialize jobs, persist a durable pending marker, and reconcile missing or unconfirmed output with reads before further writes. See [Monitor Synthetic Quota](Monitor-Synthetic-Quota.md#synthetic-ensure)."
	docOpNotes["monitor recover-synthetic-quota"] += " --expected-quota-id is required. Recovery requires expired IN-TRASH and starts a new term at recovery time."
	docOpNotes["monitor renew-synthetic-quota"] += " --expected-end-time is required as RFC 3339. ACTIVE future expiry is required. --max-days-left 7 avoids the visible early 409 Conflict."
	docOpNotes["monitor quote-renew-synthetic-quota"] = "Estimates one frozen month from the ACTIVE quota and identity-checked detail. Requires RFC 3339 ExpectedEndTime. Ignores MaxPrice, MaxDaysLeft, and NoWait; their flags are hidden. A quote never authorizes a write. See [Monitor Synthetic Quota](Monitor-Synthetic-Quota.md#synthetic-recovery-and-renewal)."
	docExampleOverride["monitor quote-renew-synthetic-quota"] = "vngcloud monitor get-synthetic-quota"

	docOpNotes["monitor create-synthetic-quota"] = "Requires --class-id, --package-id, --quantity, and explicit --max-price consent including zero. Free eligibility comes from the account's catalog and requires an absent quota. Only Basic with 10 API tests and one location is live-verified. Uses class unit price times quantity, never v1 prices. Sends one month with pay: true and buyWith {} once. MaxPrice is a local guard, not a server cap. Paid classes refuse. Every return prints Sent, Stage, Error, Quota, Created, OrderID, PaymentPending, SentAt. Only matching ACTIVE quota/detail read-back with StartTime at or after SentAt confirms. Clock skew can prevent confirmation; a concurrent matching create can satisfy it without order identity proof. --no-wait leaves an open unconfirmed attempt. --query refuses. Serialize writes and retain a durable pending marker; use read-only reconciliation after uncertainty. No raw create success body was retained. See [free Synthetic create](Monitor-Synthetic-Quota.md#free-synthetic-create)."
	docOpNotes["monitor quote-create-synthetic-quota"] = "Requires --class-id, --package-id, and --quantity. Estimates a selected free package for one month after exact quota absence and eligibility checks against the account's catalog. Only Basic with 10 API tests and one location is live-verified. Ignores MaxPrice and NoWait; their flags are hidden. Uses class unit prices, never v1 prices. Paid classes refuse. Read-only permits this quote; it never sends an order. See [free Synthetic create](Monitor-Synthetic-Quota.md#free-synthetic-create)."
	docOpNotes["monitor delete-synthetic-quota"] = syntheticDeleteEffect + " Requires --yes and --expected-quota-id. Only ACTIVE unexpired quotas with POC and auto-renew off are supported. Purge and --query refuse. Read-only refuses before requests. Every return prints Quota, Stage, Purged false, and Effect, including preflight errors. Sends the ID-less DELETE once and confirms only exact quota-route absence under the same verified principal within 60 seconds; an unproven 404 is never NotFound. The target snapshot cannot prove which resource the server deleted; a replacement race remains. NotSettled retains the attempt. Never recreate checks or quota automatically; use read-only reconciliation. See [Synthetic deletion](Monitor-Synthetic-Quota.md#delete)."
	for _, command := range []string{"create-synthetic-quota", "quote-create-synthetic-quota", "delete-synthetic-quota"} {
		docExampleOverride["monitor "+command] = "vngcloud monitor list-synthetic-packages"
	}
	docOpNotes["monitor list-synthetic-packages"] = "Lists class options, class unit packages, and v1 packages separately, with their own identifiers. Class Packages shows unit API, location, tier, and monthly unit price. Options join only by exact package ID within the class. " +
		"There is no evidenced join: class option prices stay unknown even when v1 free10 costs 0 VND. " +
		"Disabled classes stay visible. AutoRenewEligible is unknown (nil) without provider evidence. " +
		"Settings periods are shown separately; known free periods are capped by the free maximum. Read-only settings allow this read."
	docOpNotes["monitor quota-status"] = "--kind optionally selects synthetic, email, or sms, case insensitively; omitted means all three. " +
		"Returns a sequential snapshot with one UTC AsOf, not permission to write. Synthetic uses quota, detail, class catalog, and settings reads, " +
		"with detail price and class and an unknown package name. Notification price is the current list price, not a historical billed price. " +
		"Missing quotas produce none rows and exit 0. Failed rows print partial output, ignore --query, and exit 1 as QuotaStatusIncomplete. " +
		"Null means unknown; false and zero remain distinct. RenewWindowOpen describes the catalog-eligible free Synthetic timing window. " +
		"NextSafeCommand suggests renewal inside the free window or recovery for expired free trash, only with POC and auto-renew off; otherwise it suggests reads. Suggested writes require explicit guards from a fresh read. Table/text time left uses days, hours and minutes; rows without errors have a blank Error cell. " +
		"Read-only settings allow this read."
	docExampleOverride["monitor quota-status"] = "vngcloud monitor quota-status --kind synthetic"

	for _, command := range []string{"set-notification-quota-auto-renew", "delete-notification-quota"} {
		docExampleOverride["monitor "+command] = "vngcloud monitor get-notification-quota --kind SMS"
	}
	docExampleOverride["monitor set-synthetic-quota-auto-renew"] = "vngcloud monitor get-synthetic-quota"
	docOpNotes["monitor set-notification-quota-auto-renew"] = "Disables Email or SMS auto-renew with explicit --enabled=false. " +
		"Enable refuses before requests (exit 2). --expected-quota-id binds the intended snapshot. " +
		"Read-only refuses before requests. No --yes is required. Disable needs no quote. " +
		"Partial output includes Stage on uncertain errors; reconcile with reads, never retry automatically."
	docOpNotes["monitor set-synthetic-quota-auto-renew"] = "Requires explicit --enabled=true; disable refuses before requests. " +
		"Quotes and guards enable, then sends once. The observed free Basic quota returned BadRequest (400, exit 1). " +
		"A warning precedes the call for free or POC quotas. --expected-quota-id binds the intended snapshot. " +
		"Read-only refuses before requests. Partial output includes Stage on uncertain errors."
	docOpNotes["monitor delete-notification-quota"] = "Deletes an ACTIVE Email or SMS quota with auto-renew and POC off. " +
		"Requires --yes; read-only refuses before requests. --expected-quota-id binds the intended snapshot, " +
		"but the kind-wide server request has no conditional identity guard. Deleted quotas cannot be recovered by these commands. " +
		"Purge remains unavailable. Verifies the principal before and after the single DELETE, refuses redirects, and confirms deletion only from the quota read's exact 404 body; any other 404 is InvalidResponse before the send and NotSettled after it. Partial output includes Stage on uncertain errors. " +
		"Reconcile with reads and console billing; never retry automatically. See Monitor Quotas."
	docExampleOverride["monitor create-notification-quota"] = "vngcloud monitor quote-create-notification-quota --kind Email"
	docExampleOverride["monitor quote-create-notification-quota"] = "vngcloud monitor quote-create-notification-quota --kind Email"
	docExampleOverride["monitor get-notification-quota"] = "vngcloud monitor get-notification-quota --kind Email --query Quota"
	docExampleOverride["monitor get-notification-quota-usage"] = "vngcloud monitor get-notification-quota-usage --kind Email --query Usage"

	docOpNotes["monitor get-notification-quota"] = "--kind accepts Email or SMS, case insensitively. " +
		"Reads quota identity, status, expiry, and AutoRenew. Table/text timestamps show UTC. " +
		"A missing quota is NotFound (exit 4)."
	docOpNotes["monitor get-notification-quota-usage"] = "--kind accepts Email, case insensitively. " +
		"Reads message consumption and descriptions. A missing quota is NotFound (exit 4). " +
		"SMS refuses locally before requests."
	docOpNotes["monitor quote-create-notification-quota"] = "Estimates one month of Email or SMS capacity without ordering. " +
		"An omitted --package-id selects the unique zero-price package. Refuses an existing quota. " +
		"Ignores MaxPrice and NoWait supplied through JSON; their flags are hidden. " +
		"Prices are in VND; Email pre-VAT treatment is inferred and SMS VAT treatment is unverified. GuardPrice is the higher of list and quote prices. " +
		"A quote never authorizes a purchase."
	docOpNotes["monitor create-notification-quota"] = "Orders one month of Email or SMS capacity with pay: true. " +
		"Consent is finite nonnegative --max-price, default 0, without --yes. " +
		"For Email, an omitted --package-id selects the unique zero-price package, emailfree (20 emails a month). " +
		"MaxPrice is a local guard on the higher list/quote price, not a server cap. " +
		"Email quotes are inferred pre-VAT; SMS VAT treatment is unverified; actual debit can exceed estimates. A positive budget prints a stderr warning. " +
		"Read-only refuses before requests. --no-wait returns an unconfirmed Output with Quota nil. " +
		"An uncertain result prints partial Output even with an error, ignoring --query. " +
		"Serialize writes across processes per account/kind; reconcile with read-only quota reads and console billing. " +
		"A stale 404 never authorizes a retry. Monthly action accounting is unknown. " +
		"SMS orders need a listed package and sufficient --max-price. Notification renewal is unavailable. See Monitor Quotas."
}
