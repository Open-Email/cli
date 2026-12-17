# Releasing

```
make prepare                  # the waiting notes become the version they ask for (make next says it): merge releases.json in a pull request
make release                  # the version waiting in releases.json: check, tag, watch, verify
make publish VERSION=v0.9.0   # once it is out: merge releases.json again
```

That is the whole procedure. Everything below is why it has the shape it does —
read it if the release fails, or before changing it.

## The notes

`releases.json` is the CLI's release state: the notes of the changes merged
and not yet released (`unreleased`), and every version, newest first, with
its notes and the day it went out (`published`, null while it waits). It is
the shape every OpenEmail app and tool keeps (the openemail repo's
`docs/RELEASES.md`, the one place for versions and release notes), and the
openemail website copies it to write the docs' Releases page from its
published versions alone.

- **Every change writes its note** in `unreleased`, in the same pull
  request (AGENTS.md, "Release notes").
- **`make prepare`** makes the waiting notes the version they ask for
  ("Versioning", below), before the tag: nobody types the number, and a
  `VERSION=` lower than the notes ask for is refused. More merged before
  the release: prepare again, and they join the version on its way,
  raising it when they ask for more.
- **`release.sh` refuses a tag** whose version does not wait in
  `releases.json`, or with notes waiting outside it. A version with no
  notes is a release of nothing its users see (its dependencies updated, a
  rebuild): `make prepare` makes one, a patch, when no note waits, and its
  GitHub release says so in one line.
- **The workflow writes the GitHub release** from the version's notes
  (`scripts/release-state.sh notes`), in place of goreleaser's list of
  commit subjects.
- **`make publish`** marks the version out once its tag is on origin. Then
  the openemail website copies `releases.json` with `docs/reference.json` at
  the release's commit, and its next release shows them.
- **CI checks the file** on every pull request (`scripts/release-state.sh
  check`).

## What runs

`scripts/release.sh` refuses, tags, watches, then verifies:

1. **Refuses** unless you are on `main`, the tree is clean, local matches
   `origin/main`, the tag is unused, `releases.json` holds the version's notes
   with nothing waiting outside them, and CI is green **for this exact commit**.
2. **Tags** annotated and pushes, which is the only trigger the release workflow
   has (`on: push: tags: v*`).
3. **Watches** the workflow and fails loudly if it does.
4. **Verifies what a user gets**: the release has assets, the Homebrew formula
   reports the new version, and one real asset's SHA-256 matches the formula.

`goreleaser` does the publishing: cross-compiled binaries, shell completions,
deb/rpm, the GitHub release with the version's notes from `releases.json`, and
the Homebrew formula pushed to `Open-Email/homebrew-tap`.

## Why each check exists

None of these are hypothetical; each one is a failure that already happened.

**CI matched on the commit SHA, not "the latest run".** v0.2.0 was nearly cut
from a `main` whose CI was red — six login tests failed on the Linux runner and
passed on macOS, because `browserLikelyAvailable` reads `DISPLAY` on Linux and
short-circuits to true on darwin. A release cut then would have shipped from a
tree nobody had actually seen pass. Matching on SHA also stops a green run for an
*older* commit vouching for this one.

**The tap token is verified before anything publishes.** goreleaser pushes the
formula **last**, so a token that cannot write the tap gives the worst outcome
available: release and artifacts go out, the formula stays on the old version,
the run ends red, and users silently keep installing the previous release. That
is precisely what v0.1.1 did, and its formula had to be published by hand. The
check now runs as the first step of the release job, so a bad token costs two
seconds and publishes nothing.

**The post-publish verification is not ceremony.** A green workflow is not proof
that the release is usable: goreleaser can succeed while the formula's checksums
disagree with its assets, and that failure appears only in somebody's
`brew install`. The script downloads one asset and compares.

## The token

`TAP_GITHUB_TOKEN` (repo secret on `Open-Email/cli`) is a PAT that can write
`Open-Email/homebrew-tap`. To regenerate:

- **Resource owner: `Open-Email`** — not a personal account. A user-owned token
  cannot reach org repositories and fails with
  `403 Resource not accessible by personal access token`, which reads like a
  scope problem and is not one.
- Repository access: only `Open-Email/homebrew-tap`.
- Permissions: **Contents: Read and write**. Nothing else.
- Expiry: fine-grained PATs default to **30 days**. Choose a long one
  deliberately — this has already expired once between releases.
- If the org gates tokens, an owner must approve it under
  Settings → Personal access tokens → Pending requests.

Then `gh secret set TAP_GITHUB_TOKEN --repo Open-Email/cli`.

`.github/workflows/tap-token-canary.yml` checks it every Monday, so the next
expiry is a failed cron rather than a half-finished release. Run it on demand
with `gh workflow run tap-token-canary.yml --repo Open-Email/cli`.

**Diagnosing the token.** The tap is a *public* repo, so a token with no grant
still receives `200` and the full repository JSON — only the `permissions` block
is missing. Absence is the signal, which is why the checks assert
`.permissions.push == true` rather than a status code. And public visibility
never removed the need for a token: reads are anonymous, writes are not.

## Both repos must stay public

`homebrew-tap` so `brew tap` can clone it anonymously, and `Open-Email/cli`
because the formula's `url` fields point at its release assets — a public tap in
front of private assets simply fails one step later. A private tap is possible,
but then every user must authenticate to install, which suits an internal tool
and not a published CLI.

## Versioning

`ldflags` injects the tag into `internal/cli.Version`, so nothing in the source
needs bumping — `openemail version` reports whatever was tagged. Untagged local
builds report `0.1.0-dev`.

The version follows Semantic Versioning, worked out from the notes waiting in
`releases.json`: `make next` says it, `make prepare` writes it, and nobody types
it. A `breaking` note raises the major, a `new` or `changed` one the minor,
`fixed` notes alone the patch, and the release takes the highest raise any of
its notes asks for. While the CLI is at 0.x a breaking change raises the minor:
its 1.0.0 is a person's call. The rule is the openemail repo's
`docs/RELEASES.md`, "The version number", the one place for it (Benjamin's call
of 2026-12-16, Open-Email/openemail#1625). The tags made before it keep their
numbers (`v0.7.1`).

## Dry run

`make snapshot` builds everything locally and publishes nothing. Worth doing
after changing `.goreleaser.yml`, since most of that config is only exercised
during a real release.
