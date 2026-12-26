---
page_title: "Provision Outline users for OIDC"
description: |-
  Provision and retire Outline accounts that sign in through an external OIDC identity provider.
---

# Provision Outline users for OIDC

The provider manages Outline workspace accounts through the admin API. Your identity provider authenticates users, and Outline handles OIDC sign-in. Terraform does not perform an OIDC handshake, exchange tokens, set passwords, use magic-link authentication, or create API keys.

This guide targets [Outline v1.14.1, server commit `6172afe9824a23a953f1622ab20aaaae26f31b7d`](https://github.com/outline/outline/tree/6172afe9824a23a953f1622ab20aaaae26f31b7d). Compatibility with other releases is not claimed.

## Before provisioning

Configure OIDC on your Outline deployment separately, following the [Outline hosting documentation](https://docs.getoutline.com/s/hosting). Your trusted IdP must supply the matching account `email` and the boolean claim `email_verified: true` through UserInfo or the supported ID-token fallback. Matching email alone does not link a pending invitation. A missing or false verification claim causes Outline 1.14.1 to refuse that first sign-in.

The pinned [OIDC router](https://github.com/outline/outline/blob/6172afe9824a23a953f1622ab20aaaae26f31b7d/plugins/oidc/server/auth/oidcRouter.ts) reads UserInfo first and falls back to the ID token when the claim is absent. A false UserInfo claim takes precedence over a true ID-token claim. The router also accepts the string `"true"`, but configure the [standard OIDC boolean](https://openid.net/specs/openid-connect-core-1_0.html#StandardClaims) `true`. The [user provisioner](https://github.com/outline/outline/blob/6172afe9824a23a953f1622ab20aaaae26f31b7d/server/commands/userProvisioner.ts) requires that verified result before matching an existing account by email.

Only supply `email_verified: true` when the IdP has actually verified ownership of that email. Do not bypass Outline's check, inject a verification claim locally, or mark unverified addresses as verified. Provisioning an email does not prove that its owner can authenticate through your IdP.

Use an unrestricted Outline API key owned by an active admin. Obtain that key outside Terraform and set `OUTLINE_API_KEY`; set `OUTLINE_BASE_URL` to your self-hosted API URL, including `/api`. Do not put the key in committed configuration. The user resource checks the caller and refuses any modifying action against the key owner's account, including deletion. Manage that account only with another admin's key.

Check whether the account already exists. The [user data source](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/data-sources/user) reads by UUID or exact normalized email, including pending and suspended users:

```hcl
data "outline_user" "existing" {
  email = "alice@example.com"
}
```

A lookup for a missing account returns an error, not an empty result. Import existing accounts by UUID rather than trying to recreate them. Create never adopts an account. The provider checks every page of the admin-visible user list and rejects `unsent` invitations returned by `users.invite`, including conflicts caused by a concurrent invitation.

## Provision without invitation email

```hcl
resource "outline_user" "alice" {
  email              = "alice@example.com"
  role               = "member"
  suspended          = false
  suppress_email     = true
  delete_permanently = false
}
```

The resource's `id` is the UUID assigned by Outline. Use that UUID for import and later account references. This resource does not manage group memberships or transfer content.

`suspended` is required. Set it to `false` when the account should be allowed access, or `true` when it should remain suspended. The provider reconciles this explicit final state after invitation and role changes. An account can be active before its first SSO sign-in. That activation is not proof of a working OIDC login.

`suppress_email` defaults to `true`, so creation provisions the account without sending invitation email or relying on SMTP. It is creation-only; changing it later does not send or resend an invitation. Suppressing email does not disable or configure other sign-in methods on the server.

`email` is required. The provider sends a lowercase, normalized email in the invitation and preserves equivalent configured casing in Terraform state. The IdP and Outline must agree on the account email. Do not treat this resource as proof that a particular IdP will link an invitation to an SSO identity.

Omit `name` if the IdP should control the display name. It is optional and computed, with no default. Creation uses `Pending user` as the invitation name when you omit it. This avoids treating an email containing `www.` as a URL, which Outline rejects in display names. Configured names must contain 1 to 255 Unicode code points and must not contain a URL. After creation, an omitted name is unmanaged. Outline can update it at IdP sign-in. Add `name = "Alice Example"` only if Terraform should enforce that value and reapply it after sign-in changes it.

## Roles and suspended accounts

`role` defaults to `member`; supported values are `admin`, `member`, `viewer`, and `guest`.

Outline Community does not include the `guests` entitlement. On an entitled workspace, use an email outside the workspace domains. Outline invites guests directly. Guests cannot join groups. Changing a user to `guest` would remove all their group memberships, so the provider refuses the change while any remain. Remove memberships in a separate apply and avoid concurrent changes.

Outline 1.14.1 cannot change a suspended account's role while keeping it continuously suspended. With `suspended = true`, the provider refuses that change before any modifying request unless `allow_temporary_activation_for_role_change = true`. Keep the current role for offboarding, including after import. An unchanged role or name-only update does not activate the account. An explicit `suspended = false` intentionally reactivates it and does not require this option.

Opting in activates the account, changes its role and configured name, then suspends it again. Existing sessions can regain access during that interval, including the old privileges before demotion. The endpoints use separate transactions. Best-effort suspension after a write failure cannot undo access, and process death or failed cleanup can leave the account active. Inspect the account after any error.

Role defaults still apply to imported accounts. Configure `role` to match a non-member account before applying, or Terraform will plan to change it to member.

## Assign workspace access separately

An account's workspace role, group memberships, collection defaults, and explicit collection grants are separate. Use `outline_group_member` for a manual group membership, `outline_collection_group` for a group grant, and `outline_collection_user` for a direct user grant. The [integrated IAM example](https://github.com/glitchedmob/terraform-provider-outline/tree/main/examples/iam) connects all six resources and all three lookups.

Direct grants can target pending, suspended, guest, or viewer accounts. They do not activate a suspended account or prove that the target can sign in. Stored grant permission is not a summary of effective access; role-dependent server policies still apply. The direct user-grant resource refuses the current API-key owner's pair during every operation, including read and import. Outline can notify recipients when you grant access. `outline_user.suppress_email` applies only to the invitation, not to collection grants.

Outline creates an unavoidable direct admin grant for a collection's creator. A new grant resource never silently adopts it. If the creator is not a collection owner, you can import the existing `collection_id/user_id` with a different active admin's key. The provider does not manage documents, document grants, or API keys.

## Email changes and import

The provider does not implement Outline's email-change confirmation flow. Complete any rename outside Terraform. Any change to the configured `email` requires replacement, including a casing-only edit. Replacement does not rename the old account or transfer memberships or content. The default destroy policy leaves the old account suspended, then Terraform invites a separate account for the new email.

If you renamed an existing account outside Terraform and want to keep managing its UUID, back up state, update configuration to match the confirmed email, remove only that resource's state entry, then import the same UUID. Removing state does not suspend or delete the account. Do not apply between removing state and importing it.

```shell
terraform state pull > outline-state-backup.json
terraform state rm outline_user.alice
terraform import outline_user.alice 550e8400-e29b-41d4-a716-446655440000
terraform plan
```

Replace the UUID with the existing account's ID. Protect the state backup as sensitive data and keep it out of version control. Configure `email` and the required `suspended` value before import, and review role and name changes in the plan. Import initializes `suppress_email` to `true`, `delete_permanently` to `false`, and `allow_temporary_activation_for_role_change` to `false`; it sends no invitation. Use another admin's key if the target owns your current API key.

## Failed-create recovery

An invitation can commit before a follow-up read, role update, name update, or suspension request fails. Once the provider receives a newly created account's matching UUID, it retains that UUID in state before the follow-up work. Terraform taints failed creates even when their UUID is retained.

Fix the reported error, inspect the account, then untaint the resource to reconcile it in place:

```shell
terraform untaint outline_user.alice
terraform plan
terraform apply
```

Do not accept replacement blindly. Default destruction suspends and retains the account, so the next Create refuses its existing email. If state was lost, or a failed invitation response did not provide a usable UUID, find the account in Outline and import its UUID before retrying.

## Retire or delete an account

For reversible offboarding, keep the resource, set `suspended = true`, and keep the account's current role. Leave `allow_temporary_activation_for_role_change = false` to refuse temporary reactivation if its role later drifts. To hand management back to an administrator or another system without suspending or deleting it, back up state, remove only that resource's state entry, and remove its configuration before the next apply. Running destroy would invoke the account's destroy policy; removing only state while keeping the configuration would plan another Create.

With the default `delete_permanently = false`, destroy suspends the user, retains the account, memberships, and content in Outline, and removes the resource from Terraform state. A later Create with the same email refuses to adopt that account. Import its UUID to manage or activate it again.

To opt in to `users.delete`, set `delete_permanently = true` and apply that policy while the resource is still in configuration. Then review the destroy plan. Removing the resource block first uses the last deletion policy stored in state.

Deletion is irreversible through this provider. Outline 1.14.1 anonymizes and soft-deletes the user. It does not guarantee a full purge of database rows or retained content and does not delete the user's documents. Use a separate retention process if you need content erasure.

Refresh does not treat authorization errors as proof of deletion. The release returns `403 authorization_error` for a nonexistent `users.info` target. The provider independently verifies an active admin and checks every page of `users.list` with the legacy `filter = all`, including suspended accounts. Only absence from that complete list permits removal from state. A bare 403, a listed UUID, or a failed check remains an error. An unexpected `users.info` 404 also requires the complete list check, since a missing route or proxy response does not prove the account was deleted.

## What the tests verify

Container acceptance tests use a disposable Outline 1.14.1 deployment. `TestAccOIDCFirstLogin` adds an isolated fake IdP and invites each target through Terraform's `outline_user` resource before calling the released `/auth/oidc` and `/auth/oidc.callback` routes. Verified UserInfo and ID-token fallback cases exchange a code, fetch UserInfo, and obtain an Outline session. The session's `auth.info` identifies the same invited UUID and can read a pre-granted private collection. Workspace role, stored group membership, and direct and group grants stay unchanged.

Missing and false verification claims refuse linking with an `invalid-authentication` redirect notice, no session, no additional account, no authentication association, and no first-sign-in timestamp. A false UserInfo claim also refuses linking when the ID token says true. The fixture needs no SMTP, password, or real IdP credentials. ORM setup creates only the disposable workspace, operator, key, and workspace authentication configuration; it never links or signs in a target user.

Run `make testacc-oidc` for these cases. Both HTTP services publish only loopback ports, and the IdP allows only the fixture's exact loopback callback. Cleanup removes partially started stacks and volumes. The auth stack does not save service logs, and HTTP failures withhold tokens, cookies, and query strings. Treat any Terraform debug output or manually collected container logs as sensitive.

This fixture checks the pinned release's manually configured OIDC routes, not your real IdP's discovery, TLS, token policy, claim mapping, or deployment configuration. Verify first sign-in and identity linking with your actual Outline and IdP before relying on them. Other Outline versions still need their own source review and login checks.

See the [user resource](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/user) for the full schema and import behavior.
