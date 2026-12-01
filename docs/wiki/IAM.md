# IAM

`iam` is `danny.vn/vngcloud/iam`, with its own `New(cfg)`. It reads caller
identity, users, actions, policies, groups, and service accounts; see the
[IAM section of Services](Services.md#iam) for that full read list. This
page covers IAM user, service account, policy, and group writes.

See [Storage Workload Access](Storage-Workload-Access.md) for a dedicated
service account and attached S3 key for an application. Its IAM client secret
authenticates management calls; the application S3 secret is separate.
Bucket policies grant the attached key's bucket access.

## IAM users

`GetUser` takes a required `UserID` and returns `UserDetail`, including ID,
username, origin (`From`), enabled state, and epoch-millisecond `CreatedAt`
and `LastUse` (0 before first use). Nullable `MFA` exposes factor state;
contact details and factor secrets are omitted.
`ListUsers` takes optional `Name`, `Page`, and `Size`, and returns one page
under `Items`. The observed name filter matches case-insensitive substrings;
compare exact usernames and IDs. A name match never proves creation ownership.

```sh
vngcloud iam get-user --user-id <user-id>
vngcloud iam list-users --name <username>
vngcloud iam create-user --username <username> \
  --secret-file <private-directory>/password
vngcloud iam create-user --username <username> --password-file - \
  < <private-directory>/password
vngcloud iam delete-user --user-id <user-id> --yes
```

Create requires exactly one password mode. Generation defaults to 32
characters; `--password-length` accepts 8 to 50, with at least one uppercase
letter, lowercase letter, digit, and `@`. Custom account password policy can
still reject it. Supplied passwords use a private regular file or stdin,
never argv or JSON. Files may be symlinks to trusted private files. Input
allows at most 4096 bytes, removes one final LF or CRLF, preserves spaces,
and rejects controls, invalid UTF-8, and empty values. Stdin refuses a
terminal, requires EOF within 30 seconds, and honors cancellation. Stdin
password input cannot share `file://` JSON input. All commands refuse a
non-regular `file://` JSON file before reading it.

The SDK generates when `CreateUserInput.Password` is empty and returns only
generated values in `CreateUserOutput.Password`, a `vngcloud.Secret`.
Supplied passwords are never returned. Inspect both output and error:
`iam.ErrCreateUnconfirmed` retains a valid `CreatedID` from the accepted
create, while `iam.ErrUserCreateUncertain` means ownership is unproven.
`CandidateID`, when present, comes only from a name lookup and never proves
ownership. Preserve any non-empty generated password through a private
persistence path even when the SDK returns an error. Do not log `Reveal()`.

The CLI saves generated passwords on success and on both partial outcomes,
then releases its references. Success prints a redacted `Password` and the
saved `SecretFile`; supplied mode prints no secret path. Errors print no
partial success object and say whether the password was saved. Both create
outcomes use `RequestFailed` and exit 1, including when a confirmation read
failed with 401 or 404. Reconcile an uncertain outcome with
`list-users --name` and other administrators. Do not retry, trust the password,
reset a candidate, or delete a name match until ownership is established.
Create sends at most one POST and never retries a password-policy rejection.

The destination must be new, including no existing symlink. Persistence uses
exclusive creation at mode 0600 and checks write, sync, and close failures.
Only a partial file created by the call is removed; removal failure warns
that secret bytes may remain. Use a trusted private directory: parent symlinks
are followed, and Unix mode bits do not guarantee Windows access controls.
`SecretFileFailed` sends no further cloud request. It names `CreatedID` when
available, otherwise the requested username, and the manual
`vngcloud iam delete-user --user-id <id> --yes` command after reconciliation.
Process termination between create and persistence can lose the password.
Saved passwords remain after confirmation or output-rendering failures.
Go may retain copies in memory; buffer clearing is not secure erasure.

Creation attaches no policies or groups. The caller needs server permission
to create users; grant access separately with guarded policy attachment or
group membership commands. Sign-in needs the root account email, new username,
and password, plus any account controls. The tool configures no MFA factor
and does not bypass MFA. See [Configuration](Configuration.md#iam-user-profile).
Read-only refuses writes before password input, generation, or file creation.

Delete requires `--yes` and a classified caller. It refuses the caller's own
IAM user before reading the target, then requires a matching target ID and
`From == "iam"`. Root and unknown callers fail closed. `ErrSelfChange` and
`ErrPrivilegedChange` keep their CLI codes; `ErrOriginNotIAM` maps to
`RequestFailed`. Delete has no privilege or attachment refusal; the server
must authorize deletion and its 409 stays `Conflict`, with no automatic
detach. Guard checks and deletion are not atomic. DELETE retains SDK retries;
a final 404 is `NotFound`, not success. After an uncertain delete inspect the
same ID with `get-user`, never a replacement username.

Adding `ListUsersInput.Name` breaks unkeyed struct literals. Responses are
bounded: get 256 KiB, list 4 MiB, and create/delete 64 KiB. Oversized bodies
fail instead of decoding a truncated prefix. Paged IAM lists expose the returned
metadata described below. The [CLI reference](CLI-IAM.md#create-user) lists
flags.

## Reset user password

`ResetUserPassword` takes `ResetUserPasswordInput` with a required `UserID`
and either a supplied `Password` (`vngcloud.Secret`) or generation through
`PasswordLength`. Empty `Password` selects generation with the same length
and character rules as create. Supplied values are never returned.
`ResetUserPasswordOutput.Password` retains only a generated password.
Inspect both output and error, and save every non-empty generated value even
when the SDK reports a partial outcome. Never log `Reveal()`.

```sh
vngcloud iam reset-user-password --user-id <user-id> \
  --secret-file <private-directory>/password --yes
vngcloud iam reset-user-password --user-id <user-id> --password-file - \
  --yes < <private-directory>/password
```

Reset requires `--yes` and exactly one password source. `--password-length`
is only for generation. File and stdin rules match create, including private
regular files, the 4096-byte cap, a 30-second stdin deadline, and no password
in argv or JSON. Read-only refuses before password input or generation.
Generated success prints redacted `Password` and the saved `SecretFile`;
supplied mode prints neither field. Errors print no partial object.

The SDK validates input, then requires a classified caller and refuses its
own IAM user before reading the target. The target must have the requested
ID and `From == "iam"`. Reset also refuses users protected by direct or group
policies granting IAM write rights. Root and unknown callers fail closed.
Guard reads need permission; malformed or incomplete reads refuse the write.
No flag bypasses guards. The server must authorize the reset, and guard
checks and the write are not atomic.

Reset sends at most one POST with a 64 KiB response cap. A clean 204 means
acceptance. `iam.ErrNotSettled` means 204 was observed but response handling
failed; `iam.ErrUserWriteUncertain` means the reset may have reached the
server without confirmed acceptance. Both retain generated passwords and
always exit 1, including with nested 401 or 404 errors. The CLI uses
`NotSettled` and `RequestFailed`, respectively, and reports whether the
password was saved. Definite 4xx rejection returns no password or file.

The CLI saves a generated password on either partial outcome using the same
exclusive private-file rules as create. `SecretFileFailed` preserves any
outcome sentinel, distinguishes accepted from uncertain reset, and names the
validated input user ID and a manual command with a fresh private path:

```sh
vngcloud iam reset-user-password --user-id <user-id> \
  --secret-file <fresh-private-path> --yes
```

No request follows a persistence failure. Only a partial file created by this
call is removed; failed removal warns that secret bytes may remain. An
existing destination is never overwritten or removed. A saved password
survives output-rendering failures. Process termination before persistence
can lose the generated password. Use a trusted private directory and protect
saved files; clearing buffers does not securely erase process memory.

Accepted reset has no undo: treat the old password as unusable after
acceptance and potentially unusable after an uncertain send. A user read
cannot prove which password works. Coordinate any deliberate later reset
with the user and other administrators because it invalidates another
password. The tool never retries automatically, signs in as the target,
rolls back, deletes the user, or changes profiles or token caches. Previously
issued session and token revocation, forced password change, and MFA
interaction remain unverified. Reset is not a session-revocation mechanism.
See the [CLI reference](CLI-IAM.md#reset-user-password) for flags.

## Google MFA

`EnableUserMFA` and `DisableUserMFA` require `UserID` and `Method: "google"`.
They administer an existing Google factor. Enrolment and possession
verification stay with the user and an external trusted process; the SDK and
CLI expose no setup or verify operation. Email MFA and rename are unavailable.
No password, seed, code, or secret file is accepted by these commands.

```sh
vngcloud iam enable-user-mfa --user-id <user-id> --method google --yes
vngcloud iam disable-user-mfa --user-id <user-id> --method google --yes
```

`GetUserOutput.User.MFA` is nullable and contains nullable `Email` and
`GoogleAuthenticator` factors. Each factor has nullable `Verified` and
`Enabled` booleans. Missing or null means unknown, not false. This read does
not expose factor secrets or prove possession. Adding `UserDetail.MFA`
breaks unkeyed struct literals.

Both commands require `--yes`, including no-ops. Read-only refuses before any
request. SDK guards classify the caller, refuse self, root or unknown callers,
require the matching target ID and IAM origin, and refuse protected users
with direct or group IAM write rights. Guard reads require permission and
fail closed. No flag bypasses them. Unknown selected-factor state refuses
both operations. Enable also requires `Verified == true`, even for a no-op.
The server must authorize the change; guard checks and writes are not atomic.

After all guards, matching state returns `Changed == false` without a POST.
Otherwise the SDK sends one bodyless POST at most, without retry or redirect,
and makes one logical confirmation read using the caller's context. A clean
204 and matching confirmed state succeed; enable confirmation also requires
verification. No polling, automatic repeat, rollback, or sign-in runs.
Ordinary guard and confirmation reads retain configured transport retries.

Success prints `Method`, nullable `Enabled`, and `Changed`. `Changed` means
204 acceptance was observed, including when the SDK returns a partial error.
`iam.ErrNotSettled` means acceptance was observed but response handling or
confirmation failed. `iam.ErrUserWriteUncertain` means the send may have
reached the server without confirmed acceptance. Inspect SDK output and
error together; `Enabled` is nil when no trustworthy post-operation state is
available. Definite 4xx rejections return no output. The CLI prints no partial
object on error. Both outcome errors exit 1 ahead of nested 401/404 errors,
using `NotSettled` and `RequestFailed`, respectively.

Inspect `get-user` and coordinate with the user and other administrators
before a deliberate repeat. A repeat reads state and guards again; another
administrator can change state between reads and writes. Disabling MFA
creates takeover risk. Enabling a factor the user cannot access creates
lockout risk. Keep factor ownership and recovery external. Account-wide MFA
effects, session and token revocation, and password-reset interaction remain
unknown. These operations do not change profiles or token caches and do not
promise session revocation. See the
[CLI reference](CLI-IAM.md#enable-user-mfa) for flags.

## Paging and mutation evidence

`ListUsers`, `ListServiceAccounts`, `ListPolicies`, `ListGroupPolicies`,
`ListUserPolicies`, and `ListServiceAccountPolicies` return `Items` plus
nullable `PageNumber`, `PageSize`, `TotalItems`, and `TotalPages`. These fields
preserve the server's metadata: missing metadata stays `nil`, and zero is a real
value. Use the existing `Page` and `Size` inputs to request another page. Do not
infer completeness when metadata is missing. These output types replace the
former `core.List` aliases; use keyed literals and update CLI queries that
assumed an `Items`-only object.

Policy, group, and service-account mutation evidence must identify the requested
resource. Missing, conflicting, or substituted identities fail before they can
authorize a write or cleanup. Policy replacement requires an explicit name and
description in the snapshot; a group update that preserves its name requires
that name explicitly.

## Service account writes

```go
created, err := iamClient.CreateServiceAccount(ctx, &iam.CreateServiceAccountInput{
	Name:        "app",
	Description: "app service account",
})
if created != nil && created.ClientSecret != "" {
	saveSecret(created.ClientSecret.Reveal())
}
if err != nil {
	log.Fatal(err)
}

if _, err := iamClient.UpdateServiceAccount(ctx, &iam.UpdateServiceAccountInput{
	ServiceAccountID: created.ServiceAccount.ID,
	Description:      vngcloud.Ptr("renamed"),
}); err != nil {
	log.Fatal(err)
}

reset, err := iamClient.ResetServiceAccountSecret(ctx, &iam.ResetServiceAccountSecretInput{
	ServiceAccountID: created.ServiceAccount.ID,
})
if err != nil {
	log.Fatal(err)
}
newSecret := reset.ClientSecret.Reveal()

if _, err := iamClient.DeleteServiceAccount(ctx, &iam.DeleteServiceAccountInput{
	ServiceAccountID: created.ServiceAccount.ID,
}); err != nil {
	log.Fatal(err)
}
```

`ClientSecret` is a `vngcloud.Secret`, the same type `compute.CreateSSHKey`
returns for a private key: printing, logging, or JSON-encoding it gives
`"[redacted]"`, and `Reveal()` is the only way to read the value back out. See
[Compute](Compute.md#the-private-key-is-a-secret) for the full redaction
contract. When a create or reset response holds no secret,
`CreateServiceAccount` and `ResetServiceAccountSecret` return `iam.ErrNoSecret`
alongside their Output rather than succeeding silently; `ClientSecret` stays
empty in that case. If the read `CreateServiceAccount` makes to confirm a new
account fails, it returns `iam.ErrCreateUnconfirmed` alongside an Output that
still carries the create response's own ID and client secret, with every other
`ServiceAccount` field zero. A missing, invalid, or unsafe create ID also
returns `ErrCreateUnconfirmed`, preserving the secret but leaving the ID empty.
An empty ID grants no cleanup authority. Save every non-empty secret before
handling the error. The SDK withholds dependent captures and rejects credential
reflections in models and errors, including credentials sent before a token
refresh.

If a saved-file path contains the issued secret, diagnostics and `SecretFile`
redact that value. Use the original `--secret-file` argument to locate the file.

After secret-file failure, use `created.CleanupInput()` with
`iamClient.DeleteServiceAccount`, as the CLI does. It carries the create ID,
issued secret, and prior credentials through cleanup; an empty ID grants no
cleanup authority. Cleanup messages omit IDs because credentials can refresh.
`CreateServiceAccountOutput` and `DeleteServiceAccountInput` retain private
state: use keyed literals and compare public fields explicitly, since `==`
includes private identity. No flags or JSON fields are added.

An accepted `UpdateServiceAccount` whose response handling or confirmation fails
returns partial output and `iam.ErrNotSettled`. Check that sentinel before
classifying a nested HTTP or context error, and read the account before another
write.

`CreateServiceAccount` and `ResetServiceAccountSecret` are `POST` and are
sent at most once: a resend after a 401 or a followed redirect would create
a second account or rotate the secret a second time, so neither is ever
retried or resent, whatever the response. After any error that is not a
4xx `*vngcloud.APIError`, call `ListServiceAccounts` with `Name` and look
for the service account before creating it again, rather than retrying
blind. One found that way after a failed create has already lost its
client secret. A failed reset cannot be checked this way at all: there is
no read that shows whether the secret changed, so treat the previous one as
no longer trustworthy either way.

`UpdateServiceAccount`, `DeleteServiceAccount`, and `ResetServiceAccountSecret`
refuse to run, sending no request, when their target is the caller itself,
holds a policy that grants an IAM write right, such as `CreatePolicy` or
`AttachPolicyToIamUser`, found through the account's own action list, or when
the caller is a service account, whatever the target. Their guard reads and the
`DeleteServiceAccount` DELETE refuse redirects and never request the target.

A service-account caller (`user-sa` or `service-sa`) refuses every
service-account-targeted write, not only one against its own ID: GreenNode's
`userinfo` response is not confirmed to report a service-account caller's ID
in the same form as a target's ID or `ClientID`, so the SDK cannot safely
tell them apart and refuses every case rather than risk missing a real
self-change.

Neither `ErrSelfChange` nor `ErrPrivilegedChange` names the policy,
statement, or action involved, and there is no way to turn either guard
off; make such a change from the IAM console instead. `CreateServiceAccount`
has no guard: creating a service account changes no one's rights.

## Policy writes

```go
// sa is a service account from CreateServiceAccount, as shown above.
created, err := iamClient.CreatePolicy(ctx, &iam.CreatePolicyInput{
	Name: "app-read",
	Statements: []iam.Statement{
		{Effect: "allow", Actions: []string{"vserver:ListServers"}, Resources: []string{"*"}},
	},
})
if err != nil {
	log.Fatal(err)
}

if _, err := iamClient.UpdatePolicy(ctx, &iam.UpdatePolicyInput{
	PolicyID:    created.Policy.ID,
	Description: vngcloud.Ptr("read-only server access"),
}); err != nil {
	log.Fatal(err)
}

if _, err := iamClient.AttachServiceAccountPolicy(ctx, &iam.AttachServiceAccountPolicyInput{
	PolicyID:         created.Policy.ID,
	ServiceAccountID: sa.ServiceAccount.ID,
}); err != nil {
	log.Fatal(err)
}

if _, err := iamClient.DetachServiceAccountPolicy(ctx, &iam.DetachServiceAccountPolicyInput{
	PolicyID:         created.Policy.ID,
	ServiceAccountID: sa.ServiceAccount.ID,
}); err != nil {
	log.Fatal(err)
}

if _, err := iamClient.DeletePolicy(ctx, &iam.DeletePolicyInput{
	PolicyID: created.Policy.ID,
}); err != nil {
	log.Fatal(err)
}
```

`Statements` takes the API's own document shape: at least one statement,
`Effect` of `"allow"` or `"deny"`, and non-empty `Actions` and `Resources` with
no empty string. `CreatePolicy` and `UpdatePolicy` check this shape, returning
`vngcloud.ErrInvalidInput` before any request, so a document shaped like AWS's
(`Version`, `Statement`, capitalized `Effect`) fails instead of reaching the
server as an empty policy. Action, resource, and condition values are not
checked; the server checks those. `UpdatePolicy` sends a full `PUT`, so it fills
any field left nil (`Name`, `Description`, `Statements`) from the policy's
current state first. It sends this snapshot once, refusing redirects and
automatic replay. An uncertain send retains the policy ID with `ErrNotSettled`;
read and reconcile before another write.

`CreatePolicy` is `POST` and sent at most once, the same as
`CreateServiceAccount`: a resend after a 401 or a followed redirect would
create a second policy, so it is never retried or resent after any
response. After any error that is not a 4xx `*vngcloud.APIError`, call
`ListPolicies` with `Name` and look for the policy before creating it
again. `AttachServiceAccountPolicy` and `DetachServiceAccountPolicy` are
plain `POST` and `DELETE`: a repeat attach or detach is visible as the
server's own conflict or not-found response, so no such care is needed.

`CreatePolicy`, `UpdatePolicy`, `DeletePolicy`, every attach and detach,
`DeleteGroup`, `AddUserToGroup`, and `RemoveUserFromGroup` each refuse to
run, sending no request, per the rules below. Every guard also refuses for a
caller whose type cannot be classified.

| Write | Refused when |
|-|-|
| `CreatePolicy` | The statements grant an IAM write action |
| `UpdatePolicy` | The policy is managed; its current or proposed statements grant an IAM write action; or it is attached to a protected principal or group |
| `DeletePolicy` | The policy is managed, or attached to a group, an IAM user, or a service account |
| `DeleteGroup` | The group has a member or a policy attached |
| `AttachServiceAccountPolicy`, `DetachServiceAccountPolicy` | The policy grants an IAM write action, the target service account already holds one, or the caller is a service account |
| `AttachGroupPolicy`, `DetachGroupPolicy` | The policy grants an IAM write action, or the target group is protected |
| `AttachUserPolicy`, `DetachUserPolicy` | The policy grants an IAM write action, or the target user is protected |
| `AddUserToGroup`, `RemoveUserFromGroup` | The user or the group is protected |

A protected principal is the caller, an IAM user or service account holding
a policy that grants an IAM write right (an IAM user counts as protected
through a group's policy too), and a protected group is one with such a
policy attached, or with a protected principal as a member.

| Sentinel | Meaning |
|-|-|
| `iam.ErrSelfChange` | The target service account is the caller, the caller is a service account, `UpdatePolicy` targets a policy attached to the caller (or to any service account, when the caller is one), or a group membership or attach call would change the caller's own rights |
| `iam.ErrPrivilegedChange` | The target, or something it is attached to, holds a policy that grants an IAM write right, or the caller's own type could not be classified |
| `iam.ErrManagedPolicy` | `UpdatePolicy` or `DeletePolicy` targets a GreenNode-managed policy |
| `iam.ErrInUse` | `DeletePolicy` targets a policy still attached to a group, an IAM user, or a service account, or `DeleteGroup` targets a group with a member or a policy |
| `iam.ErrNoSecret` | A create or reset response reported success but carried no client secret |
| `iam.ErrCreateUnconfirmed` | A create returned a secret or identity but confirmation failed; an empty ID grants no cleanup authority |
| `iam.ErrNotSettled` | A service-account update was accepted but could not be confirmed, a policy replacement has an uncertain outcome, or `CreatePolicy`, `UpdatePolicy`, `CreateGroup`, or `UpdateGroup` succeeded but the read-back that confirms it failed; Output keeps the resource's ID. For `ResetUserPassword`, acceptance was observed but response handling failed; Output retains a generated password. For Google MFA, acceptance was observed but response handling or confirmation failed |

None of these sentinels name the policy, statement, or action involved, and
there is no way to turn any guard off; make such a change from the IAM
console instead.

## Group writes

```go
group, err := iamClient.CreateGroup(ctx, &iam.CreateGroupInput{Name: "app-readers"})
if err != nil {
	log.Fatal(err)
}
iamClient.AddUserToGroup(ctx, &iam.AddUserToGroupInput{GroupID: group.Group.ID, UserID: userID})
iamClient.AttachGroupPolicy(ctx, &iam.AttachGroupPolicyInput{PolicyID: policyID, GroupID: group.Group.ID})
iamClient.DetachGroupPolicy(ctx, &iam.DetachGroupPolicyInput{PolicyID: policyID, GroupID: group.Group.ID})
iamClient.RemoveUserFromGroup(ctx, &iam.RemoveUserFromGroupInput{GroupID: group.Group.ID, UserID: userID})
iamClient.DeleteGroup(ctx, &iam.DeleteGroupInput{GroupID: group.Group.ID})
```

`CreateGroup` always sends `mode: "iam"` with no initial members or
policies; like `CreateServiceAccount`, `CreateGroup` and `UpdateGroup` have
no guard. `AttachUserPolicy` and `DetachUserPolicy` attach a policy directly
to an IAM user, in the same shape as the group calls above.
