# CLI documentation

- Keep the README focused on installation, sign-in, and common tasks. Use plain
  language and short examples; link to guides for detailed workflows and edge cases.
- When commands, flags, defaults, authentication, or installation change, update
  the affected documentation in the same change. Update the README when setup or
  its examples change; use `docs/COOKBOOK.md`, `docs/AUTH.md`, and `docs/OUTPUT.md`
  for the detailed behavior.
- After a command, a flag, a default or a command's words change, run
  `make reference` and commit `docs/reference.json`: the website writes a page
  per command from it (open.email/docs/cli), and `go test ./...` fails while it
  is stale. It never holds `admin` or a hidden command.
- Check documented commands and flags against the current CLI help. Keep claims
  about output, pagination, and operating-system behavior specific to what the
  implementation supports.

# Release notes

- Every change a person using the CLI can see writes its note in
  `releases.json`, in the same pull request: an item of `unreleased`,
  `{ "kind": "new", "text": "…", "ref": "Open-Email/cli#N" }`, its kind
  `breaking` (a command or flag renamed or removed, `--json` reshaped, a
  default flipped), `new`, `changed` or `fixed`. Name the command or flag
  first, say what the user gets in a sentence or two, in the third person.
- A change nobody using the CLI can see (tests, a refactor, a core sync that
  changes no output, docs) writes none: say `Release note: none (<why>)` in
  the pull request's body.
- `scripts/release-state.sh check` holds the file's shape (CI runs it). How
  a release moves the notes is `docs/RELEASING.md`; how a note is written is
  the openemail repo's `docs/RELEASES.md`, "Writing a note".
