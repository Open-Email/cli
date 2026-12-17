#!/usr/bin/env bash
#
# The tests of scripts/release-state.sh: each command run against states made
# for it, in a folder of their own (the script reads the releases.json beside
# its scripts/ folder), never the repository's. CI runs it beside `check`.
#
#   scripts/release-state.test.sh
#
# The version a release takes is Semantic Versioning read off the notes'
# kinds (docs/RELEASING.md, "Versioning"): these cases hold the script to it.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/scripts"
cp "$here/release-state.sh" "$work/scripts/"
run() { "$work/scripts/release-state.sh" "$@" 2>/dev/null; }
failed=0
check() { # check <what> <expected> <actual>
  if [ "$2" = "$3" ]; then printf '\033[32m✓\033[0m %s\n' "$1"; else printf '\033[31m✗\033[0m %s: expected %s, got %s\n' "$1" "$2" "$3"; failed=1; fi
}
state() { # state <unreleased kinds, comma-separated> [waiting version]
  local notes="" kind
  IFS=, read -ra kinds <<<"$1"
  for kind in "${kinds[@]}"; do notes="$notes{\"kind\":\"$kind\",\"text\":\"A $kind change.\"},"; done
  local waiting=""
  [ -n "${2:-}" ] && waiting="{\"version\":\"$2\",\"published\":null,\"notes\":[{\"kind\":\"fixed\",\"text\":\"Waiting.\"}]},"
  printf '{"name":"cli","unreleased":[%s],"versions":[%s{"version":"0.9.2","published":"2026-12-20","notes":[{"kind":"new","text":"Out."}]}]}\n' "${notes%,}" "$waiting" > "$work/releases.json"
}

state "fixed,fixed";        check "fixes alone raise the patch" "v0.9.3" "$(run next)"
state "fixed,new";          check "a new thing among fixes raises the minor" "v0.10.0" "$(run next)"
state "changed";            check "a visible change raises the minor" "v0.10.0" "$(run next)"
state "breaking";           check "a breaking change raises the minor while at 0.x" "v0.10.0" "$(run next)"
state "fixed" "0.9.3";      check "notes joining a patch on its way keep it" "v0.9.3" "$(run next)"
state "new" "0.9.3";        check "a new thing joining a patch on its way raises it to a minor" "v0.10.0" "$(run next)"

state "fixed,new";          run prepare >/dev/null
check "prepare makes the version the notes ask for" "0.10.0 null 2 0" "$(jq -r '"\(.versions[0].version) \(.versions[0].published) \(.versions[0].notes | length) \(.unreleased | length)"' "$work/releases.json")"
check "the version waiting is the one release.sh takes" "v0.10.0" "$(run waiting)"
check "a tag of it is ready" "ok" "$(run ready v0.10.0 && echo ok)"
check "its notes are written as Markdown" "### New" "$(run notes v0.10.0 | head -1)"

state "fixed" "0.9.3";      jq '.unreleased += [{"kind":"new","text":"Joined."}]' "$work/releases.json" > "$work/s.json" && mv "$work/s.json" "$work/releases.json"
run prepare >/dev/null
check "notes join the version on its way and raise it" "0.10.0 3 0" "$(jq -r '"\(.versions[0].version) \(.versions[0].notes | length) \(.unreleased | length)"' "$work/releases.json")"

state "new";                check "a version lower than the notes ask for is refused" "refused" "$(run prepare v0.9.3 >/dev/null && echo prepared || echo refused)"
state "";                   check "nothing waiting makes the next a patch" "v0.9.3" "$(run next)"
run prepare >/dev/null
check "nothing waiting prepares a patch with no notes" "0.9.3 null 0" "$(jq -r '"\(.versions[0].version) \(.versions[0].published) \(.versions[0].notes | length)"' "$work/releases.json")"
check "a version with no notes passes check" "ok" "$(run check && echo ok)"
check "a version with no notes says so in its notes" "This version changes nothing you use: its work is all under the hood." "$(run notes v0.9.3)"
check "a version on its way takes no empty prepare" "refused" "$(run prepare >/dev/null && echo prepared || echo refused)"
state "fixed";              check "a state of the right shape passes check" "ok" "$(run check && echo ok)"
jq '.unreleased[0].kind = "added"' "$work/releases.json" > "$work/s.json" && mv "$work/s.json" "$work/releases.json"
check "a note of no kind fails check" "failed" "$(run check && echo ok || echo failed)"

exit "$failed"
