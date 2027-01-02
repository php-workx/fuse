# Stable release preparation and promotion

Do not push a release tag to start a build. A stable release is prepared
and promoted in two explicit workflows, both run on the reviewed main commit.

1. Complete reviews and the exact main-commit CI, SonarQube, CodeQL and
   coverage gates. Resolve any outstanding security, platform or distribution
   verification first.
2. Run **Prepare release candidate** with the stable tag, full source SHA and
   exact successful CI run ID. It creates a local-only tag, builds once with
   pinned Go and GoReleaser, stages only the twelve expected packages and
   checksum manifest, and uploads an immutable candidate artifact. Native
   Linux, macOS and Windows jobs verify that artifact and exercise the binaries
   for both architectures; Linux package extraction is not an installation
   test on every distribution. Packaged browser verification will be required
   when the web console is introduced.
3. Review the successful preparation run and its evidence. The run summary
   records the tag, source SHA, CI run, preparation attempt and manifest
   SHA-256. A failed, skipped or unavailable native runner blocks promotion.
   Retrying failed jobs keeps the original preparation artifact and manifest;
   rerunning preparation itself requires verification of its new artifact.
4. Run **Promote verified release** with that same tag, source SHA,
   preparation run ID and manifest SHA-256. It verifies the exact successful
   run, artifacts, CI gates and Homebrew tap authorization again. There is no
   GoReleaser or build step in promotion. It creates the exact tag, attaches
   the tested bytes to a draft, downloads and verifies them, publishes, then
   downloads and verifies the published assets. The shared tap update follows.
5. Verify the release and tap separately. If the tap job failed or was skipped
   after successful publication, dispatch **Promote verified release** with
   `tap_only: true` and the same inputs while main is still at the prepared
   commit and the preparation artifact is retained. Recovery verifies the
   existing stable tag, all published bytes and original preparation evidence
   without creating or changing any release asset. It refuses a non-latest release.

The workflows reject stale, substituted or incomplete artifacts, mismatched
commits, skipped jobs, existing tags and missing credentials. If main moves
before promotion, prepare the new reviewed commit rather than publishing a
different SHA. If promotion stops after tag or draft creation, leave the
verified candidate intact, inspect the existing tag and draft, and recover
only using the same tested manifest. Never force-move a tag or overwrite
assets with a fresh build. Do not retry a partially published release blindly.

Preparation uses read-only repository permissions. Promotion requires
repository release permission and the existing scoped shared-tap credential.
Never print or copy credentials. The ordinary CI snapshot smoke remains a
useful earlier check, but is not the final release artifact.
