# Terraform provider for Outline

[![Tests](https://github.com/glitchedmob/terraform-provider-outline/actions/workflows/test.yml/badge.svg)](https://github.com/glitchedmob/terraform-provider-outline/actions/workflows/test.yml)

The Outline provider manages workspace users, manually maintained groups, group memberships, active collections, and explicit collection group and user grants through Terraform. It looks up users by UUID or exact normalized email, and groups and collections by UUID or exact name. The API contracts and acceptance stack target Outline 1.14.1 only. Compatibility with other releases is not claimed.

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/downloads) 1.0 or later
- [Go](https://go.dev/doc/install) 1.27.1 or later

The provider uses Terraform Plugin Framework v1.19.0 and protocol 6.

## Authentication

Set `OUTLINE_API_KEY` to an Outline API key. For a self-hosted instance, set `OUTLINE_BASE_URL` to its API URL, including `/api`. The default is `https://app.getoutline.com/api`.

Explicit `api_key` and `base_url` attributes override their environment variables. The key is sensitive and sent as `Authorization: Bearer <api_key>`. Configuration validates local values and creates an HTTP client without making API requests. It does not verify the key or contact the server.

Use an unrestricted admin-owned key for group management and lookup. User, group membership, collection, and both collection-grant resources require an active workspace admin. Collection grant operations verify the caller even during refresh and import. User modifying actions refuse to target the API-key owner; use another admin's key to manage that account. `outline_collection_user` refuses the owner's own direct collection grant during every operation, including read and import, to prevent dropping or demoting the caller's stored collection control. Group membership operations support the key owner's membership and do not change workspace roles.

Set `expected_team_id` or export `OUTLINE_TEAM_ID` before managing IAM. Use the workspace UUID from `auth.info` (`data.team.id`) obtained with a trusted key, and keep it fixed when rotating credentials. The provider checks the team before accessing resources or data sources. A missing or mismatched team stops the operation. Without this optional check, a valid key for another workspace can make existing resources look deleted and lead Terraform to plan replacements.

The transport paces attempts at five per second per configured client. A bounded retry wrapper handles only verified Outline 1.14.1 pre-mutation 429 errors for `groups.create`, `users.invite`, `collections.add_user`, and `users.delete`. It requires the exact Outline error envelope, valid `Retry-After`, and consistent quota headers. Unknown or proxy 429s, malformed responses, transport errors, timeouts, and 5xx responses never replay writes.

`rate_limit_wait_seconds` defaults to `120`, a total wait budget per API call, not per Terraform operation or apply. Set it to `0` for immediate failure without retries, or explicitly choose an integer up to `3600`. Each call allows at most three retries, independently of the wait budget. The default allows an ordinary 11-group batch to wait for the 10-per-minute create quota, but normally rejects an hour-long quota wait immediately. Outline also limits invitations to 50 per hour, direct collection-user adds to 100 per hour, and user deletions to 10 per hour. Server multipliers, shared IPs, and other writers can change available quota. Each HTTP attempt keeps its separate `timeout_seconds` limit, default `30`, including pacing and response reads. Quota waits happen outside that timeout. Context cancellation or a deadline stops both attempts and waits.

See [provider configuration](docs/index.md) for the schema, timeout, and example, and [bulk applies](docs/guides/bulk-applies.md) for shared quotas, batching, hourly waits, and partial-apply recovery.

## Resources and data sources

The provider has six resources and three data sources. It does not manage documents, document grants, or API keys.

- [User resource](docs/resources/user.md), manages accounts by UUID, with explicit suspension state and suspension on destroy by default
- [User data source](docs/data-sources/user.md), looks up one account by UUID or exact normalized email, including pending and suspended accounts
- [Group resource](docs/resources/group.md), manages manual groups by UUID and rejects externally synchronized groups
- [Group data source](docs/data-sources/group.md), looks up one group by UUID or exact, case-sensitive name
- [Group member resource](docs/resources/group_member.md), manages one user's membership and permission in a manual group, with `group_id/user_id` import
- [Collection resource](docs/resources/collection.md), manages active collections by stable UUID, with private default access, public sharing disabled, and destruction blocked by default
- [Collection data source](docs/data-sources/collection.md), reads active or archived collection metadata by UUID or exact, case-sensitive name, including private collections
- [Collection group resource](docs/resources/collection_group.md), manages one explicit collection/group grant with required `read`, `read_write`, or `admin` permission and `collection_id/group_id` import; synchronized groups are supported
- [Collection user resource](docs/resources/collection_user.md), manages one explicit direct collection/user grant with required `read`, `read_write`, or `admin` permission and `collection_id/user_id` import; the key owner's own pair is refused

For a currently suspended user with `suspended = true`, a role change is refused before any write by default. `allow_temporary_activation_for_role_change` defaults to `false`, including on import. Keep the current role for offboarding. Explicitly setting the option to `true` permits activation, role/name changes, then resuspension. Existing sessions can regain access during that interval; best-effort cleanup cannot undo access or guarantee resuspension after failure or process death. Intended reactivation with `suspended = false` needs no opt-in, and an unchanged role or name-only update does not activate a retired account.

Collection defaults, direct user grants, group grants, and workspace roles are separate. Both collection-grant resources manage only their configured pair, not the full grant set or effective access. Their required permission has no default. Delete removes only that pair. A direct `read` grant does not cap access from defaults or a `read_write` group grant.

Outline unavoidably grants the collection creator direct collection-admin membership. The provider never silently adopts it. If the creator is not a collection owner, you can import that pair with a different active admin's key. Direct grants can target pending, suspended, guest, and viewer accounts, but cannot activate a suspended account or guarantee every action allowed by server policies. See the [collection user resource](docs/resources/collection_user.md) for role-dependent policies, same-pair upsert races, last-manager protections, and failed-create recovery. Outline can notify recipients when you grant access. `outline_user.suppress_email` applies only to the invitation, not to collection grants.

A collection owner's direct grant cannot be managed, even with a different key. Outline removes ownership when the grant is downgraded or deleted. The provider checks `ownerIds` on every operation, including refresh and import. To keep ownership, remove the grant from configuration and run `terraform state rm ADDRESS` if it is tracked. To manage the grant instead, change ownership in Outline first.

Outline Community does not include the `guests` entitlement. On an entitled workspace, use an email outside the workspace domains. Outline invites guests directly. Guests cannot join groups. Changing a user to `guest` would remove all their group memberships, so the provider refuses the change while any remain. Remove memberships in a separate apply and avoid concurrent changes.

Omitted collection `permission` means private, not unmanaged; import existing collections by stable UUID and match `permission`, `description`, and `sharing` before applying. Soft deletion trashes published collection content, including archived documents, and has no provider restore operation. Apply `allow_destroy = true` before destruction, or remove state and configuration to stop managing without deletion. Admin metadata access does not grant access to private documents.

See the [import guide](docs/guides/import.md) for all six resource formats, the [integrated IAM example](examples/iam) for all six resources and three lookups, and the [multiple-instance guide](docs/guides/multiple-instances.md) for explicit aliases with separate URLs and sensitive API-key variables. See [provisioning users for OIDC](docs/guides/oidc.md) for invitation, import, offboarding, and recovery behavior. The provider does not configure authentication, perform an OIDC handshake, or verify an IdP login.

## Development

```shell
git clone git@github.com:glitchedmob/terraform-provider-outline.git
cd terraform-provider-outline
make fmt-check
make lint
make test
make build
```

`make lint` runs `go tool golangci-lint` v2.13.2, pinned in the root `go.mod`. No separate installer is needed. If the linter rejects newer Go export data, run `GOTOOLCHAIN=go1.27.1 make lint` with the module's Go version. `make test` covers provider configuration, group, user, group membership, collection, and explicit collection-grant behavior, schema validation, protocol 6, generated IAM contracts, timeouts, bearer headers, and redirect protection using local HTTP fixtures. With `TF_ACC` unset, acceptance tests skip. Unit tests need no Outline credentials, Docker, or running instance. Local HTTP tests drive Terraform itself to verify failed-create taint and `terraform untaint` recovery for groups, users, memberships, collections, and collection grants. If `terraform` on PATH is a version-manager shim that cannot run with an isolated HOME, set `TF_ACC_TERRAFORM_PATH` to the installed Terraform executable for both `make test` and `make testacc`.

The official Outline OpenAPI source is pinned and committed under `openapi/`, separate from a release-verified correction overlay. `make generate` uses oapi-codegen v2.8.0 to generate Go models and client methods for 29 IAM operations, including `users.update` with a required target UUID. `make check-generated` rejects tracked and untracked client drift without fetching a live spec. See [API generation](openapi/README.md) for provenance, v1.14.1 compatibility, corrections, calling conventions, and limits. Commit generated `internal/client/client.gen.go` with its sources.

### Acceptance tests

Install Terraform and Docker, start a local Docker daemon, and select its context. Then run:

```shell
make testacc
```

`make testacc` sets `TF_ACC=1` and runs all serial `TestAcc` tests with a 40-minute timeout. The acceptance job allows 50 minutes for setup, image pulls, compilation, tests, and cleanup. It preserves an explicit `DOCKER_HOST`; otherwise it uses the active Docker context's endpoint. Testcontainers starts a separate Compose project for each test from `integration/compose.yml`, with Outline 1.14.1, PostgreSQL 16, and Redis 7. Outline binds to a dynamically chosen loopback port. The first run needs access to the container registries to pull the images.

The runner clears inherited `OUTLINE_TEAM_ID`, `OUTLINE_API_KEY`, and `OUTLINE_BASE_URL`. It never tests against an instance or credentials supplied through those variables. After the services are healthy, it copies `integration/bootstrap.cjs` into the disposable Outline container. The fixture refuses a nonempty database, refuses images other than 1.14.1, and uses the released image's ORM hooks to create a team, admin, and unrestricted API key. Tests pass that ephemeral key and local API URL explicitly in their provider configuration. The fixed database password and application secrets in Compose are test-only values, not deployment credentials.

Group tests cover the lifecycle, import, drift correction, out-of-band deletion, and ID/name lookups across multiple pages, including duplicate and missing names. The release rejects duplicate manual names, so `integration/duplicate-group.cjs` inserts one duplicate into the isolated database with ORM validation and hooks disabled. Terraform still looks it up through real HTTP. The test then renames it and deletes it through the API. Default Compose stacks disable the server's rate limiter to populate pagination fixtures. `TestAccRateLimitRealMiddleware` alone adds `integration/compose.rate-limit.yml`, pinned to Outline 1.14.1 with the limiter enabled and multiplier 1. Its eleven-group Terraform batch observes a real Redis-backed 429, waits beyond the default 30-second attempt timeout, and finishes with eleven distinct untainted UUIDs. The next plan is empty with unchanged state; destroy removes all remote groups and state. A pass-through observer logs only verified public error bodies and quota headers, never credentials. A guarded fixture pre-exhausts credential buckets to verify zero-budget failures and immediate default-budget failures for all three hourly routes without creating 50/100 resources or sleeping an hour. Those requests still reach the released middleware. This proves rejection handling, not natural exhaustion of the hourly quotas or successful hour-long retries. The [fixture audit](integration/README.md) describes the source checks and guards. Local HTTP tests still cover retry limits, cancellation, ambiguous failures, and Terraform partial-state behavior. Cleanup captures service logs and removes the project's containers and volumes, including after a failed startup. Go saves logs under `_artifacts/`; the acceptance workflow uploads them on failure. Treat test artifacts as sensitive because test configuration contains the ephemeral API key.

User acceptance tests cover admin API provisioning without SMTP, including `admin`, `member`, `viewer`, and Community rejection of `guest`. Licensed guest paths use local HTTP fixtures.

`make testacc-oidc` runs `TestAccOIDCFirstLogin` with `integration/compose.oidc.yml` and a disposable Node-based fake IdP. Terraform invites the target through `outline_user`, then an HTTP client with a browser cookie jar follows the released Outline auth routes through authorization-code exchange and UserInfo. Verified UserInfo and ID-token fallback cases create a real session for the same UUID, preserve the viewer role, group membership, and direct and group grants, and read a pre-granted private collection. Missing or false `email_verified` refuses linking without a session, duplicate account, authentication association, or first sign-in. UserInfo false also overrides ID-token true. The router accepts string `"true"`, but deployments should use boolean `true` from a trusted IdP that has verified email ownership.

The OIDC fixture needs no SMTP, passwords, or real IdP credentials. ORM bootstrap configures only the workspace, operator, API key, and workspace auth provider; `integration/oidc-inspect.cjs` makes read-only observations and never emits stored tokens. Both HTTP services publish only loopback ports, and the IdP permits only the exact local callback. Cleanup removes partial stacks and volumes. OIDC service logs are not captured, and HTTP failures withhold auth response bodies and query strings. Terraform debug output and manually collected logs can still contain secrets. This checks Outline 1.14.1's manually configured routes, not a real IdP's discovery, TLS, or token policy. Verify your own IdP and deployment before relying on first-login linking.

Group member acceptance tests cover pending invited users, `member`/`admin` permission changes, import, existing-pair refusal, drift correction, removal, and refresh after out-of-band membership or parent deletion. They check that membership changes preserve workspace roles and unrelated memberships. The fixtures need no passwords, SMTP, or sign-in. The live pagination fixture has 102 memberships with the target after page one. Tests also cover self-membership, forbidden responses, and refusal after a group becomes synchronized. `integration/group-member-fixture.cjs` uses guarded ORM setup only to attach or detach synchronization in the disposable workspace. Malformed-response handling has local HTTP tests. The server's same-pair concurrent upsert race cannot be prevented by preflight; coordinate writers as described in the [resource documentation](docs/resources/group_member.md).

Collection acceptance tests cover CRUD, stable UUIDs, Markdown, private/read/read_write transitions, sharing, import, drift, remote deletion, and paginated exact-name lookups with duplicate names. They verify admin-only list visibility, archived lookups, unsupported resource defaults, team-scoped 404 responses, state retention on workspace mismatch, and preservation of access when permission is omitted. Deletion tests observe trashed published and archived documents, detached drafts, and retained grant rows. `integration/collection-fixture.cjs` only seeds or observes those disposable documents, toggles empty test archives, or creates a second isolated workspace. Documents and document grants remain outside the provider's managed scope.

Collection group acceptance tests cover all three explicit grant roles, refusal of existing pairs, import, drift, missing grants and parents, 102-grant pagination, last-manager protections, and archived or inaccessible collection state retention. They verify that default access, unrelated collection grants, group names, and group user memberships stay unchanged. Inherited `read_write` access remains distinct from an explicit `read` grant. Externally linked and synchronized groups receive manual grants without changing their membership. `integration/collection-group-fixture.cjs` only toggles guarded empty archives and synchronization setup; grant mutations use the released HTTP API. HTTP fixtures cover malformed responses and concurrent delete confirmation. No credentials or deployment configuration outside the disposable stack are used.

Collection user acceptance tests cover all three stored permissions, import, existing-pair refusal, replacement, drift, missing grants and parents, direct-grant pagination, last-manager protections, and archived or forbidden state retention. They verify API-key and collection owner refusal and intentional import of the creator's automatic admin grant with another admin key. Removing a direct grant preserves default and group access, unrelated grants, workspace roles, suspension, and group memberships. Viewer tests distinguish explicit write access from role-limited sharing, download policy, and the export endpoint's minimum workspace role. `integration/collection-user-fixture.cjs` only toggles guarded empty archives and the disposable team's export preference; grant mutations use HTTP. The integrated case wires all six resource types with UUID and email/name lookups, imports every resource, repairs drift in place, and destroys only its disposable fixtures. Provider unit tests also verify that separately configured clients keep their own origins and bearer keys during concurrent requests.

CI and the disposable fixtures target `1.14.1` only. `OUTLINE_VERSION` selects the image, but bootstrap and version-specific fixtures reject other releases. Audit the API and update the pins together before testing a new release.

### Documentation

`docs/` is generated by HashiCorp tfplugindocs v0.25.0, pinned as a tool in the root `go.mod`. Do not edit generated pages directly. The OIDC, import, multiple-instance, and bulk-apply guides are static sources under `templates/guides/`, copied into `docs/guides/` during generation.

- Edit page prose and warnings in `templates/`.
- Edit schema descriptions in Go `MarkdownDescription` strings under `internal/provider/`. Include defaults and validator constraints there; Terraform's schema export does not expose them.
- Edit Terraform examples in `examples/`. Resource `import.sh` files are documentation snippets. Replace placeholder UUIDs and match the target configuration before importing. Group member import uses `group_id/user_id`; configure `permission = "admin"` for an imported admin membership or the default will reconcile it to `member`. Collection import uses a stable UUID, not a short URL ID; match current access, description, and sharing settings to avoid applying defaults after import. Collection group import uses `collection_id/group_id`; collection user import uses `collection_id/user_id`. Both discover the stored grant permission; configure that required permission explicitly because it has no default. Direct user grant import requires an active admin key owned by someone other than the target. In aliased configurations, import uses the provider selected on the target resource block.

Run `make generate-docs` and `make validate-docs`, then `make fmt-check`. Commit the sources and generated `docs/` together. Generation needs Go and Terraform, but no Outline credentials or Docker. Docs CI uses Terraform 1.14.7, checks tracked and untracked output for drift, and validates Registry structure. Validation does not execute examples or imports.

### Releases

The tag-triggered release workflow follows the Kaneo repository's signed GoReleaser configuration, with GoReleaser pinned to v2.18.2. It needs repository secrets `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` before a release can succeed. This repository does not configure those secrets.

The provider has not been published to the Terraform Registry. The source address in examples is the intended address and is not installable from the Registry yet. Building the provider or generating documentation does not publish a release.

## License

Provider code is licensed under the [Mozilla Public License 2.0](LICENSE). The upstream OpenAPI specification and code generated from it retain the [BSD-3-Clause license](openapi/LICENSE).
