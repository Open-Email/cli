#!/usr/bin/env bash
#
# The CLI's release state, releases.json: the notes of the changes merged and
# not yet released, and every version, newest first, each with its notes and
# the day it went out (null while it waits for its release).
#
# It is the same shape as every OpenEmail app's and tool's (the openemail
# repo's docs/RELEASES.md, the one place for versions and release notes, and
# its packages/releases, which reads them in TypeScript). The openemail
# website copies this file to write the docs' Releases page from its
# published versions, so a version shows there only once it is out.
#
#   scripts/release-state.sh check              the file is a release state: run by CI
#   scripts/release-state.sh next               the version the notes ask for (SemVer, from their kinds)
#   scripts/release-state.sh waiting            the version waiting for its release, if one is
#   scripts/release-state.sh prepare [v0.9.0]   the waiting notes made the next version (the one `next` says
#                                               when none is given), before `make release`
#   scripts/release-state.sh ready v0.9.0       v0.9.0 waits with its notes and nothing waits outside it: release.sh asks
#   scripts/release-state.sh notes v0.9.0       its notes as Markdown: the release workflow's GitHub release
#   scripts/release-state.sh publish v0.9.0 [2026-12-18]
#                                               marked out (today, UTC, by default) once its tag is on origin
#
# Each note is { "kind": "breaking" | "new" | "changed" | "fixed", "text": "…",
# "ref": "Open-Email/cli#N" }: a change writes its note in `unreleased`, in the
# same pull request (AGENTS.md, "Release notes").
set -euo pipefail

STATE="$(cd "$(dirname "$0")/.." && pwd)/releases.json"
KINDS='["breaking","new","changed","fixed"]'
HEADINGS='{"breaking":"Breaking","new":"New","changed":"Changed","fixed":"Fixed"}'
# What a version with no notes says in their place: a release of nothing its
# users see (its dependencies updated, a rebuild), as openemail's
# docs/RELEASES.md says it ("Writing a note"), word for word.
NO_NOTES='This version changes nothing you use: its work is all under the hood.'

die() { printf '\033[31m✗\033[0m %s\n' "$*" >&2; exit 1; }
ok()  { printf '\033[32m✓\033[0m %s\n' "$*" >&2; }

command -v jq >/dev/null || die "jq is required"

# The version a command names, numbers alone: v0.9.0 is 0.9.0.
number() {
  local version="${1:-}"
  [[ "$version" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "a version looks like v0.9.0 (got '${version}')"
  printf '%s' "${version#v}"
}

# Writes the state jq makes of it ($@ are jq's arguments), two spaces, its
# keys in the order they came.
rewrite() {
  local next
  next=$(jq "$@" "$STATE")
  printf '%s\n' "$next" > "$STATE"
}

# Every problem of the file, one a line; nothing when it is a release state.
problems() {
  jq -r --argjson kinds "$KINDS" '
    def note_problems($where):
      if type != "object" then "\($where) is no note"
      else
        (if (.kind | IN($kinds[])) then empty else "\($where).kind is \(.kind | tojson): one of \($kinds | join(", "))" end),
        (if (.text | type) == "string" and (.text | length) > 0 and ((.text | contains("\n")) | not) then empty
         else "\($where).text is no one-line note" end),
        (if has("ref") and ((.ref | type) != "string" or ((.ref | test("^((Open-Email/[a-z0-9-]+)?#[1-9][0-9]*|OPE-[1-9][0-9]*)$")) | not))
         then "\($where).ref is \(.ref | tojson): Open-Email/cli#N, #N or OPE-N" else empty end),
        (keys - ["kind", "text", "ref"] | .[] | "\($where) holds \(.), which has no place there")
      end;
    def parts: split(".") | map(tonumber);
    (if .name == "cli" then empty else "name is \(.name | tojson), and this is the CLI'"'"'s state" end),
    (keys - ["$schema", "name", "unreleased", "versions"] | .[] | "the state holds \(.), which has no place there"),
    (.unreleased | if type == "array" then (to_entries[] | .key as $k | .value | note_problems("unreleased[\($k)]")) else "unreleased is no list" end),
    (.versions | if type != "array" then "versions is no list" else
      (to_entries[] | .key as $i | .value |
        (if (.version | type) == "string" and (.version | test("^[0-9]+\\.[0-9]+\\.[0-9]+$")) then empty else "versions[\($i)].version is \(.version | tojson)" end),
        (if .published == null or ((.published | type) == "string" and (.published | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}$"))) then empty
         else "versions[\($i)].published is \(.published | tojson): a day, 2026-12-18, or null" end),
        (if .published == null and $i > 0 then "versions[\($i)] (\(.version)) is not published, and only the newest may wait" else empty end),
        (if (.notes | type) == "array" then (.notes | to_entries[] | .key as $k | .value | note_problems("versions[\($i)].notes[\($k)]"))
         else "versions[\($i)].notes is no list: one note a change, or none for a release of nothing its users see" end),
        (keys - ["version", "published", "summary", "notes"] | .[] | "versions[\($i)] holds \(.), which has no place there")),
      ([.[] | .version | select(type == "string" and test("^[0-9]+\\.[0-9]+\\.[0-9]+$"))] as $vs
        | range(1; $vs | length) as $i
        | if ($vs[$i - 1] | parts) > ($vs[$i] | parts) then empty else "versions are newest first, each once: \($vs[$i - 1]) before \($vs[$i])" end)
    end)
  ' "$STATE"
}

# The version the notes ask for, Semantic Versioning read off their kinds
# (docs/RELEASING.md, "Versioning"; the openemail repo's docs/RELEASES.md,
# "The version number"): the version waiting for its release, raised if the
# notes now ask for more, else the newest published one raised. Any
# `breaking` raises the major (the minor while at 0.x), any `new` or
# `changed` the minor, `fixed` alone the patch; the highest raise wins, and
# a raised part resets the ones after it.
next_version() {
  jq -r '
    def parts: split(".") | map(tonumber);
    def raise($after; $notes):
      ($after | parts) as [$major, $minor, $patch]
      | ($notes | map(.kind)) as $kinds
      | if ($kinds | index("breaking")) and $major > 0 then "\($major + 1).0.0"
        elif ($kinds | index("breaking")) or ($kinds | index("new")) or ($kinds | index("changed")) then "\($major).\($minor + 1).0"
        else "\($major).\($minor).\($patch + 1)" end;
    (first(.versions[] | select(.published != null) | .version) // "0.0.0") as $out
    | if (.versions | length) > 0 and .versions[0].published == null then
        (raise($out; .versions[0].notes + .unreleased)) as $raised
        | if ($raised | parts) > (.versions[0].version | parts) then $raised else .versions[0].version end
      else raise($out; .unreleased) end
  ' "$STATE"
}

cmd="${1:-}"
shift || true
case "$cmd" in
  next)
    # With no note waiting and no version on its way, the next release is a
    # patch of nothing its users see.
    printf 'v%s\n' "$(next_version)"
    ;;
  waiting)
    jq -r 'if (.versions | length) > 0 and .versions[0].published == null then "v" + .versions[0].version else empty end' "$STATE"
    ;;
  check)
    found=$(problems)
    [ -z "$found" ] || die "releases.json is no release state:
$found"
    ok "releases.json is a release state"
    ;;
  prepare)
    [ -z "$(problems)" ] || die "releases.json has problems: scripts/release-state.sh check"
    # With no note waiting, a release of nothing its users see is a patch with
    # no notes; a version already on its way has nothing to take.
    if [ "$(jq '.unreleased | length' "$STATE")" -eq 0 ] && jq -e '(.versions | length) > 0 and .versions[0].published == null' "$STATE" >/dev/null; then
      die "no note waits, and v$(jq -r '.versions[0].version' "$STATE") is already on its way"
    fi
    asked=$(next_version)
    num=$(number "${1:-v$asked}")
    [ "$(printf '%s\n%s\n' "$asked" "$num" | sort -t. -k1,1n -k2,2n -k3,3n | head -1)" = "$asked" ] \
      || die "v$num is lower than the notes ask for (v$asked): a release takes the highest raise any of its notes asks for"
    waiting=$(jq -r 'if (.versions | length) > 0 and .versions[0].published == null then .versions[0].version else "" end' "$STATE")
    if [ -n "$waiting" ]; then
      # A version on its way whose tag is out is published first: its notes are told.
      if git ls-remote --exit-code --tags origin "refs/tags/v$waiting" >/dev/null 2>&1; then
        die "v$waiting is out: make publish VERSION=v$waiting first, then prepare the next"
      fi
      # The notes join it, and raise it when they ask for more (a patch becomes a minor when a new thing joins it).
      rewrite --arg v "$num" '.versions[0].version = $v | .versions[0].notes += .unreleased | .unreleased = []'
      ok "the waiting notes joined the version on its way, now v$num, still waiting for its release"
    else
      newest=$(jq -r '.versions[0].version // "0.0.0"' "$STATE")
      [ "$(printf '%s\n%s\n' "$newest" "$num" | sort -t. -k1,1n -k2,2n -k3,3n | tail -1)" = "$num" ] && [ "$newest" != "$num" ] \
        || die "v$num is not after v$newest, the newest version"
      rewrite --arg v "$num" '.versions = [{ version: $v, published: null, notes: .unreleased }] + .versions | .unreleased = []'
      ok "the waiting notes are v$num, waiting for its release: commit releases.json, merge it, then make release VERSION=v$num"
    fi
    ;;
  ready)
    num=$(number "${1:-}")
    [ -z "$(problems)" ] || die "releases.json has problems: scripts/release-state.sh check"
    jq -e --arg v "$num" '.versions[0].version == $v and .versions[0].published == null' "$STATE" >/dev/null \
      || die "releases.json has no v$num waiting for its release: make prepare VERSION=v$num, commit it, merge it"
    [ "$(jq '.unreleased | length' "$STATE")" -eq 0 ] \
      || die "notes wait outside v$num: make prepare VERSION=v$num again, so the release says everything it carries"
    ok "v$num waits with its notes"
    ;;
  notes)
    num=$(number "${1:-}")
    jq -e --arg v "$num" 'any(.versions[]; .version == $v)' "$STATE" >/dev/null || die "releases.json has no v$num"
    jq -r --arg v "$num" --argjson kinds "$KINDS" --argjson headings "$HEADINGS" --arg none "$NO_NOTES" '
      .versions[] | select(.version == $v) as $entry
      | [ ($entry.summary // empty),
          (if ($entry.notes | length) == 0 then $none else empty end),
          ($kinds[] as $k
            | [$entry.notes[] | select(.kind == $k) | "- " + .text] as $items
            | select($items | length > 0)
            | ("### " + $headings[$k]), ($items | join("\n"))) ]
      | join("\n\n")
    ' "$STATE"
    ;;
  publish)
    num=$(number "${1:-}")
    day="${2:-$(date -u +%F)}"
    [[ "$day" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die "a day looks like 2026-12-18 (got '$day')"
    jq -e --arg v "$num" '.versions[0].version == $v and .versions[0].published == null' "$STATE" >/dev/null \
      || die "releases.json has no v$num waiting for its release"
    git ls-remote --exit-code --tags origin "refs/tags/v$num" >/dev/null 2>&1 \
      || die "v$num is not on origin: a version is published once its release is out"
    rewrite --arg d "$day" '.versions[0].published = $d'
    ok "v$num is published, out on $day: commit releases.json in a pull request; the website's next copy of it shows it"
    ;;
  *)
    die "usage: $0 check | prepare vX.Y.Z | ready vX.Y.Z | notes vX.Y.Z | publish vX.Y.Z [YYYY-MM-DD]"
    ;;
esac
