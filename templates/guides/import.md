---
page_title: "Import existing objects - Outline"
description: |-
  Adopt existing Outline collections, users, groups, group memberships, and explicit collection group or user grants without recreating them.
---

# Import existing objects

Import adds an existing object to Terraform state. It does not create the object or make omitted configuration values unmanaged. Match the configuration to the existing object and review the next plan before applying. Example UUIDs are placeholders.

Use an unrestricted Outline API key owned by an active workspace admin. Set `OUTLINE_API_KEY` and, for a self-hosted instance, `OUTLINE_BASE_URL` including `/api`. Keep credentials and state backups out of version control. These contracts target Outline 1.14.1 only. With provider aliases, import uses the provider configured on the target resource block. Keep its IDs in that instance; see the [multiple-instance guide](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/guides/multiple-instances).

Set `expected_team_id` or export `OUTLINE_TEAM_ID` before managing IAM. Use the workspace UUID from `auth.info` (`data.team.id`) obtained with a trusted key, and keep it fixed when rotating credentials. The provider checks the team before accessing resources or data sources. A missing or mismatched team stops the operation. Without this optional check, a valid key for another workspace can make existing resources look deleted and lead Terraform to plan replacements.

All six resources support import. The three data sources read existing users, groups, and collections without adopting them. Documents, document grants, and API keys are not managed.

## Import a collection

Find the collection's stable UUID through the Outline API or the [collection data source](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/data-sources/collection). Do not use its short URL ID, full URL, or name as the import ID. UUIDs must be canonical lowercase and nonzero. Name lookup includes archives and rejects duplicate exact names, so use UUID lookup when names are ambiguous.

Archived collections cannot be imported into the resource. Restore them outside Terraform first. A collection with the server's `admin` default permission also cannot be imported. Change its default outside Terraform to `read`, `read_write`, or private, or use the data source without managing it.

Write a resource block matching the current values. For example, if the collection has read-only default access and allows public document sharing:

```hcl
resource "outline_collection" "engineering" {
  name          = "Engineering"
  description   = "Engineering documentation"
  permission    = "read"
  sharing       = true
  allow_destroy = false
}
```

Use the CLI to import its UUID, then inspect the plan:

```shell
terraform import outline_collection.engineering 550e8400-e29b-41d4-a716-446655440000
terraform plan
```

Or use a declarative import block with Terraform 1.5 or later, alongside the matching resource block:

```hcl
import {
  to = outline_collection.engineering
  id = "550e8400-e29b-41d4-a716-446655440000"
}
```

Review `terraform plan` before applying the import block. A declarative import can also apply planned configuration changes; it is not a promise of an import-only apply.

Collection defaults are enforced after import. Omitted or null `permission` means private and removes default workspace access, omitted `description` clears it, and omitted `sharing` disables public document sharing. Match these attributes explicitly to avoid an unwanted private reset or other changes. Import resets the local `allow_destroy` guard to false.

Import itself does not change grants. The collection resource does not manage direct user or group grants, and making a collection private leaves those grants in place. Manage explicit grants separately with the [collection group resource](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/collection_group) and [collection user resource](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/collection_user). A later update from `read_write` to another default can create a caller-admin grant if the caller has no direct membership. Admin metadata access is not private-document access.

## Other import formats

Each resource page documents its full import behavior.

- [Users](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/user) use the account UUID, not email. Match `email`, set the required `suspended` value, and configure the current role if it is not `member`. Omit `name` to leave it unmanaged or configure the name Terraform should enforce. Import initializes `suppress_email` to true, `delete_permanently` to false, and `allow_temporary_activation_for_role_change` to false. A role change on a currently suspended account with planned `suspended = true` is refused unless you explicitly enable that option and accept temporary access and possible failed resuspension. Keep the current role to leave the account continuously suspended. Use another admin's key to manage the API-key owner's account.
- [Groups](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/group) use the group UUID, not name or external identifier. Match `name`, `description`, and `disable_mentions`. Externally linked or synchronized groups cannot be imported.
- [Group memberships](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/group_member) use `group_id/user_id` in that order, with exactly one slash and two UUIDs. Match both parent IDs. Set `permission = "admin"` for an admin membership, or the default reconciles it to `member`. This is not Outline's `userId-groupId` presenter ID.
- [Collection group grants](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/collection_group) use `collection_id/group_id` in that order, with exactly one slash and two canonical lowercase, nonzero UUIDs. Match both parent IDs. Import discovers the stored permission; configure the required `permission` as `read`, `read_write`, or `admin` to match it. There is no default. Externally linked and synchronized groups are supported. Archived collections are refused, but a collection's `admin` default is allowed because this resource does not edit it. Do not use the server's grant-row UUID.
- [Direct collection user grants](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/collection_user) use `collection_id/user_id` in that order, with exactly one slash and two canonical lowercase, nonzero UUIDs. Match both parent IDs and the required stored `read`, `read_write`, or `admin` permission. There is no default. Import reads the explicit direct grant, not the user's effective access or group/default permissions. Archived collections are refused; an `admin` collection default is allowed. The target must not own the current API key, including during import and refresh. Do not use the server's grant-row UUID.

```shell
terraform import outline_user.alice 8b58a9b0-043e-4b76-a0b7-a164674537cf
terraform import outline_group.engineering 550e8400-e29b-41d4-a716-446655440000
terraform import outline_group_member.alice 550e8400-e29b-41d4-a716-446655440000/8b58a9b0-043e-4b76-a0b7-a164674537cf
terraform import outline_collection_group.engineering 550e8400-e29b-41d4-a716-446655440000/8b58a9b0-043e-4b76-a0b7-a164674537cf
terraform import outline_collection_user.alice 550e8400-e29b-41d4-a716-446655440000/8b58a9b0-043e-4b76-a0b7-a164674537cf
```

Import each object, membership, or grant into only one resource address and one Terraform state. Literal parent UUIDs do not establish dependencies. When Terraform manages the parents, reference their `id` attributes in membership or grant configuration so Terraform orders creation and destruction correctly.

## Import a creator's direct grant intentionally

Outline unavoidably creates a direct collection-admin grant for the collection creator. A new `outline_collection_user` never silently adopts that grant. It also refuses to manage the API-key owner's own direct grant during create, read, import, update, and delete, to prevent dropping or demoting the caller's stored collection control.

A collection owner's direct grant cannot be managed, even with a different key. Outline removes ownership when the grant is downgraded or deleted. The provider checks `ownerIds` on every operation, including refresh and import. To keep ownership, remove the grant from configuration and run `terraform state rm ADDRESS` if it is tracked. To manage the grant instead, change ownership in Outline first.

If the creator is not a collection owner and you intend to manage the pair, use an unrestricted key owned by a different active workspace admin. Configure the existing collection UUID, creator UUID, and `permission = "admin"`, then import `collection_id/user_id`. Import does not change the grant. Review the plan before any permission change; the server can refuse removal or downgrade of the last stored collection-admin grant across direct user and group grants.

If a failed create retained a trusted pair ID and the grant exists, fix the error and untaint that resource to reconcile in place. Import the existing pair if state was lost. A retained pair ID does not prove the write committed. See the [direct-grant recovery instructions](https://registry.terraform.io/providers/glitchedmob/outline/latest/docs/resources/collection_user#failed-create-recovery) before accepting replacement.

## Stop managing without deleting

Removing a resource block normally plans destruction, not a handoff. For a collection, the default guard blocks that destruction; applying `allow_destroy = true` permits destructive deletion of collection content.

To hand an object back to another system, back up state, remove only its state entry, and remove its configuration before the next apply. For a collection:

```shell
terraform state pull > outline-state-backup.json
terraform state rm outline_collection.engineering
```

Protect the backup as sensitive data. Keeping the resource block after removing state plans creation again. Collections permit duplicate names, so that plan can create a second collection rather than recover the existing one.
