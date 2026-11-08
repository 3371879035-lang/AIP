# Retired Upstream Release Workflows

These unmodified Reasonix workflows are compatibility test inputs, not AIP
release entry points. GitHub Actions does not discover workflows in this directory.
Their original workflow-call paths, domains, package names and signing identities
are intentionally preserved so existing compatibility tests can still exercise
the inherited contracts. Do not copy them back to `.github/workflows` to release AIP.

Retired together: stable tag relay and orchestrator, CLI/Homebrew publisher, npm
publisher, Desktop/SignPath/R2 publisher, release-note generation, Pages deployment,
and upstream release issue notifications. No cloud resources or published packages
are deleted. This change only takes effect on GitHub after the relevant branch is
updated; older refs and already-running workflows are not changed locally.

AIP builds use the root Makefile and `scripts/build-aip-windows.ps1`; Windows CI
uses that same package script. This does not establish an AIP public signing,
automatic update or website publication service. Reusable signing verification,
packaging implementations, service source and their tests remain in the repository.

The legacy shell suite remains runnable as `bash scripts/release-workflows.test.sh`
but no longer gates AIP CI. On 2026-09-26 it failed on `v1.2.3-rc.1` in the retained
CLI publication decision script; the same failure was reproduced from the pre-change
Git version. It is not evidence that AIP packaging fails, nor a passing legacy suite.
The upstream public-release wording checker is likewise not an AIP product policy.
Root Go tests still verify the inherited signing contract in a disposable layout
and check that the active workflow graph no longer reaches upstream signing.
