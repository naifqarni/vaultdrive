# Releases, supply chain and upgrades

How vaultdrive is versioned and released, what a release contains and how to
verify it, the checks that guard the supply chain, and how an operator
upgrades. The workflows are `.github/workflows/release.yml` (publishing),
`security.yml` (vulnerability and pinning checks) and the `upgrade` job in
`ci.yml`.

## Versions and branches

Versions follow [Semantic Versioning](https://semver.org/) and are git tags
`vMAJOR.MINOR.PATCH`, with a pre-release suffix on the way to a release:

| Stage | Tag | Cut from |
|---|---|---|
| Alpha | `v0.2.0-alpha.1` | `main` |
| Beta | `v0.2.0-beta.1`, `-beta.2`, ... | `release/0.2` |
| Release candidate | `v0.2.0-rc.1`, ... | `release/0.2` |
| Release | `v0.2.0` | `release/0.2` |
| Patch | `v0.2.1` | `release/0.2` |

While the major version is 0, a minor release may change behavior; the
changelog's **Upgrade notes** say what an operator has to do.

**Feature freeze.** A beta starts a release branch: `git switch -c release/0.2
main && git push -u origin release/0.2`. From then on the branch takes fixes
only. Fix on `main` first, then cherry-pick to the release branch with
`git cherry-pick -x` (the `-x` records where it came from) and open a pull
request against `release/0.2`. CI, the security checks and the upgrade test run
on pull requests to and pushes on `release/**` exactly as on `main`. Features
keep landing on `main` for the next minor version. A fix that only applies to
the release branch (the code moved on `main`) goes straight to the branch, with
a line in its pull request saying why.

The release workflow refuses a tag whose commit is on neither `main` nor
`release/MAJOR.MINOR`.

## Cutting a release

1. On the branch the tag will be on, in `CHANGELOG.md`, rename
   `## [Unreleased]` to `## [0.2.0-beta.1] - YYYY-MM-DD`, start a new empty
   `## [Unreleased]` above it, and update the compare links at the bottom.
   Check that **Upgrade notes** lists every manual step and every migration
   that is slow on large databases. Merge that through a pull request.
2. Tag the merged commit and push the tag:

   ```sh
   git fetch origin && git switch release/0.2 && git pull
   git tag -a v0.2.0-beta.1 -m "vaultdrive v0.2.0-beta.1"
   git push origin v0.2.0-beta.1
   ```

3. The **Release** workflow runs (about an hour, most of it the web apps
   image). It publishes the GitHub release only when every job passed; a
   failing scan or a reproducibility mismatch stops it before anything is
   announced. To re-run it for an existing tag (after a transient failure),
   use *Run workflow* on the Release workflow with the tag.
4. Verify the published release yourself as below, then announce it.

Pre-releases (any tag with a `-` suffix) are marked as pre-releases on GitHub
and do not move the `X.Y` or `latest` image tags.

### One-time repository settings

These are settings in GitHub, not files, so they are done by a repository
admin once:

- Protect `v*` tags with a tag ruleset (only admins create, nobody updates or
  deletes), and `release/*` branches with the same rules as `main`.
- After the first release, set the `vaultdrive` and `vaultdrive-web` packages
  on ghcr.io to public (*Package settings*, *Change visibility*), or operators
  will need a token to pull them.
- Turn on Dependabot alerts and security updates (*Settings*, *Code security*).

## What a release contains

| Artifact | Where | Signed | Provenance | SBOM |
|---|---|---|---|---|
| Server image, linux/amd64 and linux/arm64 | `ghcr.io/naifqarni/vaultdrive:<version>` | cosign (keyless) | SLSA v1 (GitHub attestation) and BuildKit `mode=max` | SPDX, attached as a cosign attestation and by BuildKit |
| Web apps image, linux/amd64 | `ghcr.io/naifqarni/vaultdrive-web:<version>` | cosign | same | same |
| Binaries for Linux, macOS and Windows (amd64, arm64) | release assets `vaultdrive_<version>_<os>_<arch>.tar.gz` / `.zip` | through `SHA256SUMS` | SLSA v1 over every file in `SHA256SUMS` | `vaultdrive_<version>_sbom.spdx.json` and `.cdx.json` (CycloneDX) |
| Checksums | `SHA256SUMS` | `SHA256SUMS.sigstore.json` (cosign bundle) | | |

Stable releases also move the image tags `<major>.<minor>` and (server only)
`latest`. Deployments should name a full version or, better, a digest.

Signing is keyless: there is no private key to keep or leak. The signature is a
short-lived certificate from Sigstore's Fulcio that names this repository's
release workflow and the tag it ran for, logged in Sigstore's public
transparency log (Rekor). Verifying checks that identity.

## Verifying a release

With [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 2.4 or later and the
[GitHub CLI](https://cli.github.com/):

```sh
V=v0.2.0
ID="https://github.com/naifqarni/vaultdrive/.github/workflows/release.yml@refs/tags/$V"
ISSUER=https://token.actions.githubusercontent.com

# Images: the signature, the SBOM attestation and the build provenance.
cosign verify ghcr.io/naifqarni/vaultdrive:${V#v} --certificate-identity "$ID" --certificate-oidc-issuer $ISSUER
cosign verify-attestation --type spdxjson ghcr.io/naifqarni/vaultdrive:${V#v} \
  --certificate-identity "$ID" --certificate-oidc-issuer $ISSUER > /dev/null
gh attestation verify oci://ghcr.io/naifqarni/vaultdrive:${V#v} --repo naifqarni/vaultdrive

# Binaries: the checksums file's signature, then the archive against it.
gh release download $V --repo naifqarni/vaultdrive -p 'SHA256SUMS*' -p 'vaultdrive_*_linux_amd64.tar.gz'
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json --certificate-identity "$ID" --certificate-oidc-issuer $ISSUER
sha256sum --ignore-missing -c SHA256SUMS
gh attestation verify vaultdrive_${V#v}_linux_amd64.tar.gz --repo naifqarni/vaultdrive
```

The release notes print the same commands with the image digests filled in.
Kubernetes clusters can enforce this at admission with Sigstore's
policy-controller or Kyverno, using the identity and issuer above.

## Reproducible builds

The same commit builds to the same bytes, so anyone can check that a release
was built from the source it claims:

- **Inputs are pinned.** The Go toolchain is the `toolchain` line in `go.mod`;
  Go modules are fixed by `go.sum`; base images and the Dockerfile frontend are
  pinned by digest; GitHub Actions by commit SHA; the web apps by the
  WebClients commits in `e2e/*.lock` and pnpm's frozen lockfile.
- **Outputs carry no build-time noise.** Binaries are built with `-trimpath`,
  `-buildvcs=false` and an empty build ID. Archives have sorted entries, owner
  0, and every time set to `SOURCE_DATE_EPOCH`, the commit's time
  (`tools/release/build.sh`). Images are built with `SOURCE_DATE_EPOCH` and
  BuildKit's `rewrite-timestamp`.
- **The release checks it.** It builds the binaries twice from a clean cache
  and compares `SHA256SUMS`, and rebuilds the server image without cache and
  compares the linux/amd64 manifest digest with the pushed one.

To reproduce a release yourself:

```sh
git clone https://github.com/naifqarni/vaultdrive && cd vaultdrive && git checkout v0.2.0
tools/release/build.sh v0.2.0 /tmp/dist     # needs go.mod's toolchain; GOTOOLCHAIN=auto fetches it
diff /tmp/dist/SHA256SUMS <(gh release download v0.2.0 -p SHA256SUMS -O - | grep -v _sbom)

docker buildx build --platform linux/amd64 --no-cache --provenance=false --sbom=false \
  --build-arg VERSION=v0.2.0 --build-arg SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) \
  --label org.opencontainers.image.source=https://github.com/naifqarni/vaultdrive \
  --label org.opencontainers.image.revision=$(git rev-parse HEAD) \
  --label org.opencontainers.image.version=0.2.0 \
  --output type=oci,dest=/tmp/img.tar,rewrite-timestamp=true .
tar -xOf /tmp/img.tar index.json | jq -r '.manifests[0].digest'   # equals the release's linux/amd64 digest
```

The web apps image is built from pinned inputs the same way, but a webpack
build of Proton's apps is not yet checked to be byte-for-byte repeatable; that
is the next step for it.

## Vulnerability scanning

`security.yml` runs on every pull request, on pushes to `main` and
`release/**`, and daily. Each check fails on a **high or critical** finding that
has a fix available:

| Check | What it looks at |
|---|---|
| govulncheck | Go code: only vulnerabilities in functions the code can reach, in modules and in the standard library of the pinned toolchain. |
| Grype, source tree | `go.mod` and the npm lockfiles in the repository. |
| Grype, server image | The image's SBOM (the binary's modules and the distroless base). |
| npm audit, web apps | `web/audit/run.sh drive` and `docs`: `pnpm audit --prod` on the pinned WebClients lockfiles, limited by `web/audit/audit.mjs` to the apps the web image ships and the workspace packages they use. Proton's build tools (`@proton/pack`, `@proton/i18n`) are left out because their code runs on the build machine and is not in the bundles. |
| npm audit, repository | `e2e/` and `tools/cryptovectors/`, all dependencies. |
| Pinning | `tools/release/check-pinned.sh`: every action pinned to a SHA, every base image to a digest. |

The release workflow runs Grype again on each image it pushes and on the
binaries' SBOM, and the npm audit before building the web image, so a release
cannot ship with a known high-severity issue that has a fix.

**Exceptions.** When a finding does not affect vaultdrive (the vulnerable code
is not reachable, or only on a platform it never runs on), accept it with a
reason and an expiry date at most 90 days out, after which the check fails
again and someone must look at it anew:

- npm, web apps: `web/audit/allowlist.json`, `accepted`.
- Grype: `.grype.yaml`, `ignore`, with the reason and date in a comment.
- govulncheck has no ignore list: a reachable vulnerability must be fixed, by
  upgrading the module or the toolchain.

The two accepted today are a client-side ReDoS in react-router (a crafted link
can hang the visitor's own tab) and a DOMPurify bypass that needs an option
WebClients does not use. Both go away when `e2e/webclients.lock` moves to a
newer WebClients commit.

## Dependencies

Dependabot (`.github/dependabot.yml`) opens pull requests every Monday: Go
modules, GitHub Actions (it moves the pinned SHA and its version comment
together), the base images in both Dockerfiles (by digest), and the npm
packages in `e2e/`, `tools/cryptovectors/` and `sdk/watermark/`. Minor and
patch updates are grouped; majors come one at a time. Security updates are
opened as soon as an advisory appears.

Not covered by Dependabot, and bumped by hand:

- **The Go toolchain** (`toolchain` in `go.mod`, and the `golang` image tag
  and digest in `Dockerfile`, which must match it). govulncheck fails when the
  pinned toolchain has a reachable standard-library vulnerability, which is
  the signal to bump it. Keep to a supported Go release (the two newest).
- **Proton's web apps** (`e2e/webclients.lock`, `e2e/docs-webclients.lock`,
  and the Node images in `web/Dockerfile`). A bump needs the e2e rig to pass,
  because the tests' selectors are tied to the client version, and every
  `web/scripts` patch to apply: the build stops on a patch that no longer
  matches unless `web/expected-skips.txt` lists it for that build, with the
  reason. Run the build with `WEB_PATCH_SKIPS=warn` to see every miss at once.
- **Release branches.** Dependabot only targets `main`; cherry-pick security
  updates to `release/*`.

## Upgrade test

Every pull request, push and release runs the upgrade test
(`tools/upgradetest/run.sh`, `make upgrade-test`), on Postgres:

1. Build the previous release (the highest `v*` version not tagged on this
   commit) and this commit. On main, CI starts instead from the commit in
   `UPGRADE_FROM` (`.github/workflows/ci.yml`): upgrades are supported only
   from the Postgres-only schema (PR 469), which no release tag has yet, so
   it is the build ranlab.dev runs. Move it forward when ranlab.dev moves,
   and drop it once a release is tagged after the fold.
2. Create two accounts with the old release's `user add`, start it, and through
   the API give each a volume, nested folders, files of random bytes, a renamed
   file and a trashed file (`tools/upgradetest seed`). Read everything back on
   the old release.
3. Stop it. `vaultdrive migrate` lists the pending migrations; start the new
   release on the same data, which migrates.
4. Check that no migration is pending, then sign each account in (SRP
   verifiers and keys survived), find every folder and file under its parent
   or in the trash with its name, download every file and compare its SHA-256,
   upload a new file and read it back, and create another account with the new
   CLI (`tools/upgradetest check`).

Run it with `DB=postgres://user:pass@host/db?sslmode=disable` (an empty
database), against any release with `FROM=v0.1.0-alpha.1`, or against
signed release binaries you downloaded with `OLD_BIN=... NEW_BIN=...`.

## Upgrading a deployment

The operator's step-by-step version, with the compose commands, is
[runbook.md, section 4](runbook.md#4-update--roll-back).

1. **Read the release notes** of every version between yours and the target,
   especially **Upgrade notes**. Skipping versions is fine: migrations run in
   order, and the upgrade test covers the jump from the previous release.
2. **Verify** the image or binary as above.
3. **Back up.** `docker compose exec vaultdrive vaultdrive backup -out
   /backups/before-<version>`, and a `pg_dump`.
4. **Look at the migrations**, if you like: run the new version's `vaultdrive
   migrate` against the data (it lists pending migrations without applying
   them).
5. **Switch the version.** With the release images, pin the version in a
   `deploy/compose.override.yaml`:

   ```yaml
   services:
     vaultdrive:
       image: ghcr.io/naifqarni/vaultdrive:0.2.0
       build: !reset null
       pull_policy: always
   ```

   then `docker compose up -d` and wait for `docker compose ps` to show
   `(healthy)`. Building from source works as before
   ([self-hosting.md](self-hosting.md#upgrades)).
6. **Check**: `vaultdrive migrate` says all migrations are applied, sign in
   with the web app, open a file.

**Rolling back.** Older versions refuse a database a newer one migrated, and
`restore` refuses a database at another schema version, so a rollback puts the
backup from step 3 into an **empty** database: stop the server, drop and create
the database, `pg_restore` the dump, and start the old version. The full commands, tried
in the drill of 2026-12-25, are in [runbook.md](runbook.md#42-roll-back).
Anything written after the upgrade is lost, so decide quickly.
