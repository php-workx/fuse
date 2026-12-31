# Filesystem target rules

Fuse uses the existing shell AST's argument-role facts and bounded analysis,
not a substring match for a potentially destructive program name. These rules
are an additional guardrail, not an operating-system sandbox or a claim that an
arbitrary executable or archive is safe.

| Operation | Default decision |
|---|---|
| `rimraf` or `del-cli` of a known ordinary path | CAUTION (`builtin:fs:recursive-helper`) |
| Move an explicit ordinary path to Trash | SAFE (reversible-intent heuristic; deletion may still be irreversible on some systems) |
| Permanent Trash removal (`trash-empty`, `empty-trash`, `empty-trash-cli`, `trash-rm`, supported `trash --empty`) | APPROVAL (`builtin:fs:trash-empty`) |
| Archive creation or mutation | Existing CAUTION rule `builtin:exfil:tar-create` (retains the `exfiltration` tag) |
| Sensitive literal deletion or archive output path | APPROVAL (`builtin:fs:sensitive-target`) |
| Catastrophic root/system deletion target or protected Fuse/Claude settings path | BLOCKED, non-overridable |
| Archive extraction without verified manifest and destination semantics | APPROVAL, incomplete inspection (including local destinations) |
| An unresolved destructive target, archive operation or relevant execution context | APPROVAL, incomplete analysis, not a reusable grant |
| Recognized read-only list/test/help or supported `del-cli --dry-run` | SAFE unless existing restrictions apply |

New configurable rules use the existing `filesystem` tag; `disabled_builtins`,
`disabled_tags`, and `tag_overrides` retain their existing semantics for these
rules. Explicit hardcoded and incomplete-analysis floors cannot be disabled by
these settings. The existing tar staging rule ID and tag remain unchanged.
Independent intents remain independently configurable: a sensitive archive output
can match both archive staging and sensitive-target rules. The strongest enabled
intent drives the decision; dry-run intents are recorded without suppressing
other enabled intents. Ordinary built-in regex rules receive the legacy masked
command, not raw target operands.

The supported runner subset includes literal `npm exec`, `npx`, `pnpm exec/dlx`,
`yarn exec/dlx`, and `bunx` when argument ownership is identifiable. Options
that own values are not mistaken for child executable names; `--` stops option
parsing. A package specifier matching a known helper preserves its operation
risk, but Fuse does not certify the downloaded implementation, package scripts,
or the package manager's external state. A package-name argument to `--package`
is not itself evidence that this binary executes. Workspace/directory-selection
options introduce incomplete context for recognized target operations. An explicit
`npm exec --script-shell` (including global placement before `exec`) introduces
unresolved execution context even if the child is otherwise recognizable; shorthand
script dispatch and unknown option layouts are not treated as verified targets.

Target validation is lexical and intentionally conservative. Environment
expansions, shell or helper globbing, actual `..` path components (including
internal components of literal destructive/output paths), and opaque payloads
cannot establish a concrete target. Lexical cleaning cannot resolve a symlink’s
parent; a previously recognized hardcoded restriction remains BLOCKED. No archive is unpacked, inspected by
executing a utility, or remotely fetched. Archive extraction's actual member
paths and link traversal are not verified; listing/test modes do not assume
arbitrary unknown switches are safe. The tar option parser distinguishes
old-style, short/attached, and long forms and tracks values separately from mode
flags. The known archive-output rule applies to explicit creation/mutation
outputs. Runtime symlinks, archive member data, wrappers and filesystem races
are outside what a lexical classifier can prove. Windows-specific native tools
retain their existing separate rules; these helpers' documented POSIX-style
argument forms are the scope of this addition.

## Semantic references

The rules are independently written using Fuse's existing AST and policy
machinery. Command semantics consulted (no external implementation copied):

- [npm exec](https://docs.npmjs.com/cli/v11/commands/npm-exec/) and [npx](https://docs.npmjs.com/cli/v11/commands/npx/)
- [pnpm exec](https://pnpm.io/cli/exec) and [Yarn exec](https://yarnpkg.com/cli/exec)
- [rimraf CLI](https://github.com/isaacs/rimraf#command-line-interface), [del-cli](https://github.com/sindresorhus/del-cli)
- [trash-cli](https://github.com/andreafrancia/trash-cli), [macos-trash](https://github.com/sindresorhus/macos-trash), [empty-trash-cli](https://github.com/sindresorhus/empty-trash-cli)
- [GNU tar manual](https://www.gnu.org/software/tar/manual/html_node/All-Options.html), [Info-ZIP UnZip](https://infozip.sourceforge.net/UnZip.html)

All paired normal/risk regression inputs are strings passed to the pure
classifier. They are never executed by tests.
