# Shell analysis coverage and limits

Fuse analyzes submitted commands as data. It does not execute candidate
commands, run expansions, read inherited environment values to resolve shell
words, or expand filesystem globs. Analysis evidence is separate from the
risk decision; an unresolved execution-sensitive role requires at least
APPROVAL, and an existing mandatory BLOCKED decision remains BLOCKED.

## Supported static subset

The Bash-compatible AST records word source offsets, decoded literal values,
and unknown values. Literal and concatenated quoted words, supported direct
argv wrappers, and literal shell/eval payloads are analyzed through existing
policy rules. Unknown executable words, unquoted glob/brace expansion,
unknown destructive operands, writable redirection destinations, shell or
interpreter payloads, and unproven execution contexts are distinct roles.
Ordinary data arguments to output and read-only search tools are not
escalated solely because they contain an expansion.

The static subset intentionally does **not** propagate even apparently
simple variable assignments across statements yet. Variables, values sourced
from files, command/process substitution results, indirect or arithmetic
expansions, inherited values, aliases, and function overrides are not resolved
to runtime values. Actual substitution commands are analyzed as commands,
not executed. A literal sourced script is inspected only when its referenced
file is available and its format supported. A script operand outside the
recognized interpreter/extension subset remains incomplete rather than being
treated as a known command. An unresolved executable/script
operand cannot receive credit for a coincidentally named local file.

Direct wrapper coverage follows the existing bounded option parsers, including
literal eval and find child commands. An actual parsed brace expansion is
unknown; a literal or escaped brace filename is not treated as an expansion. Runtime find placeholders and xargs
stream arguments are unknown where they occupy execution-sensitive roles.
Uninspected interpreter input (including streams and here-strings) requires
approval. A static shell or supported Python heredoc can be inspected;
an unquoted heredoc containing runtime expansion cannot certify the eventual
executable text. A process-substitution destination is not automatically an
unknown filesystem target: its receiver command is analyzed separately. Relative
file output destinations on a single outer simple command use the existing
protected-path and symlink-aware output checks when the request cwd is an
existing absolute directory. This holds regardless of the executable or data
receiver. Unknown cwd and nested/compound relative redirects without proven
local context are incomplete; numeric descriptor duplication, movement and
closure are not file destinations. Absolute lexical redirect protection and
inert-output role handling remain independent.
Some existing normalized-text rules still overmatch inert quoted data;
the role evidence does not remove a pre-existing protective rule.

An SSH remote body is classified as command text, never certified by reading
a similarly named local script. Chroot, WSL execution, supported container
exec forms, directory-changing find predicates (`-execdir`/`-okdir`), and
wrapper cwd changes have no local file-identity proof. A compound cwd change
without a proven leading literal absolute cwd likewise cannot certify later
relative scripts. Context-changing wrapper options and tool-family grammar
are intentionally partial. Unknown remote/container configuration and the
contents of foreign filesystems are not inferred.

PowerShell/CMD keep their existing dialect-specific extraction and fallback
rules. Bash-compatible AST facts are not a claim of full PowerShell, CMD,
zsh, fish or ksh semantics; explicit unmodeled shell-dialect code requires
approval. More precise dialect coverage and quoted-data false-positive
reduction are separate follow-on work.

The pre-existing mktemp cleanup exception applies only to its restricted
straight-line setup, cleanup and plain descendant path proof. A parent
traversal, additional expansion, or single-quoted non-expanding variable is
not proof that a target remains inside the temporary directory. Explicit
restrictive user rules still apply to this otherwise narrow exception.

### Additional evidence codes

| Code | Meaning |
| --- | --- |
| `dynamic_target` | Unresolved execution-sensitive operand or writable destination |
| `dynamic_payload` | Uninspected executable text, including interpreter stdin |
| `dynamic_context` | Execution context cannot be proven from the local request |
| `unsupported_shell_dialect` | Explicit code in an unmodeled shell dialect |

## Request-level resource limits

| Resource | Limit |
| --- | --- |
| Raw command | 10 KiB |
| Role-analysis AST node visits | 1,024 total across raw and recursive role passes |
| Raw/extracted and normalized classification text | 64 KiB cumulatively across passes and recursion |
| Existing wrapper/inline recursion | Depth 3 |
| Prospective referenced inputs | 32 during raw role analysis |
| Actual inspection/binary-verification attempts | 32 across the request, including retry attempts |
| Script scanner buffer | 1 MiB per file |
| Full referenced-file digest | 32 MiB per file |
| Aggregate full-content hashing (files and interpreter binaries) | 256 MiB per request |
| Binary verification attempts | 3 on changing identity |

The scanner buffer and full digest are independent: a normal truncated scan
still computes the complete digest, if within the full-hash limits. The
larger aggregate hash budget accommodates typical interpreter binaries while
preventing repeated unbounded full-file reads. The unchanged interpreter
identity cache also requires matching file identity, size and modification
time; replacing a file with equal size and modification time forces a rehash.
A changing inode/size/time, cancellation, or exhausted byte budget returns no
claim of complete content digest for the affected input. The ordered
`ClassifyResult.InputDigests` aggregate records each observed referenced
input across direct, normalized, compound, and extracted inline children.
A full digest is a SHA-256 hex string; an empty entry records unavailable
identity. The decision key uses the legacy single-digest encoding and
colon-delimited ordered parts, with an explicit `unverified` marker for an
empty entry. A nested script mutation therefore changes the decision key;
an unavailable identity retains incomplete, scoped one-use evidence.
The existing per-subcommand `FileHash` remains a direct-inspection diagnostic.

Role analysis shares text and node counters across raw, normalized and
recursive passes. The legacy structural parser is additionally bounded by
raw/extracted text size and recursion; a restriction-only emergency scan of
the original bounded text/direct call spans preserves recognized hardcoded,
user, and bundled BLOCKED decisions without recursive classification or file
reads. No budget result certifies a partially analyzed command. Existing
request-context, one-use approval rules for incomplete analysis still apply;
no ordinary reusable grant is created from this evidence.

Hook and Codex execution contexts propagate cancellation, and checks occur
between AST visits, inspection attempts, and streaming hash reads. An OS
operation already blocked in the kernel cannot always be interrupted, and
metadata checks cannot prevent all concurrent mutations or post-classification
execution changes. This is a guardrail, not a kernel sandbox or a claim to
fully model shell runtime state or eliminate TOCTOU.

## Regression and performance verification

The original B2 paired corpus has 18 inert cases. Its optional static
assignment control deliberately remains incomplete/APPROVAL. The literal
`rm -r` control remains SAFE/`unknown_simple` (the draft originally assumed
complete, before status was observable). The unknown wrapper shell-body
challenge now has the more precise `dynamic_payload` code. The other
decision contracts, including the existing dynamic catastrophic BLOCKED
case, are retained. The complete original 62-case B1–B4 draft was also
classified in a disposable CLI sandbox; no submitted fixture command was
executed. Unfinished B3/B4 behavior is not claimed complete.

Existing decision-expectation changes are narrowly intentional:

- `cd "$WORKSPACE" && git status --short`: CAUTION → APPROVAL (unresolved cwd).
- `git status > >(sh)`, `bash <(cat ./install.sh)`, `source <(cat ./env.sh)`,
  and `cat ./install.sh > >(sh)`: CAUTION → APPROVAL (uninspected code input).
- Five golden pipe fixtures (Python, Node, two download-to-shell cases,
  and base64-to-shell) and the existing download-to-shell unit/sentinel:
  CAUTION → APPROVAL (uninspected executable bytes).
- `find . -name "*.tmp" -exec rm {} +`: CAUTION → APPROVAL
  (runtime destructive operands).
- The old unquoted heredoc scoped-environment fixture is now an incomplete
  payload/APPROVAL regression; its quoted-heredoc variant retains the
  original CAUTION and scoped-setup reason.

No existing BLOCKED expectation is downgraded. File identity regressions
exercise sparse oversized disposable files, an unchanged small full digest,
aggregate byte consumption, cancellation between actual reads, real inode
replacement, and deterministic repeated identity mismatch. Test and benchmark
candidate strings are data only.

Run the repeatable classifier benchmark with:

```sh
go test ./internal/core -run '^$' -bench BenchmarkTrackB2 -benchmem -benchtime=100ms -count=3
```

Measured on one Linux amd64 cloud machine using Go 1.26.12, median of three
100 ms runs (not a general latency guarantee):

| Case | B1 (8ee8031) | B2 |
| --- | ---: | ---: |
| Known simple command | 35 µs | 33 µs |
| Known compound | 140 µs | 152 µs |
| Literal shell payload | 209 µs | 204 µs |
| Small script digest | 78 µs | 80 µs |
| Over-limit role nodes | 7.66 ms | 5.32 ms |
| 33 MiB script, over full-hash limit | 96.72 ms (hashed) | 97 µs (not hashed) |
| Pre-cancelled classification | Not implemented | 72 µs |

The bounded path avoids the oversized read, and repeated unchanged interpreter
identity reads use the existing cache. A result without a complete digest
cannot assert that the file's contents were verified.

### Command-specific argument roles

The classifier distinguishes broad process selectors from positive literal PID
operands and read-only signal queries. Shell startup-file variables are only
considered as executable-input roles when assigned to a receiving shell;
ordinary text containing the same names is not a startup assignment.
Git's explicit `-C` chain is resolved against the request cwd, with explicit
repository/work-tree paths resolved in the resulting context. Unproven paths
require approval; proven directory identities contribute digests to the
classification decision key. This is path evidence, not a guarantee of Git
configuration or repository contents.

For AWS, gcloud and Azure CLI, the classifier consumes a documented subset of
common global flags with their actual operands. Only recognized command paths
are candidates for read-only rules; an unresolved service, group or action
requires approval, while known action data is separate. A flag value that
happens to be `list` or `show` is not a read-only command. Unknown option grammar is not silently
interpreted as a safe command. For `find`, predicate values, child commands,
and file-output actions are distinct roles: ordinary, proven single-field predicate data remains
inert, while unknown expression positions or field splitting prevent proof
of the action. File outputs use the same sensitive-destination checks and
mandatory device/configuration write rules as redirects.

These roles follow the command documentation rather than reconstructing or
executing CLI behavior: [Git](https://git-scm.com/docs/git),
[AWS CLI](https://docs.aws.amazon.com/cli/latest/reference/),
[gcloud](https://docs.cloud.google.com/sdk/gcloud/reference/),
[Azure CLI](https://learn.microsoft.com/en-us/cli/azure/azure-cli-global-parameters),
[Bash startup files](https://www.gnu.org/software/bash/manual/html_node/Bash-Startup-Files.html), and
[GNU Findutils](https://www.gnu.org/software/findutils/manual/html_mono/find.html).
