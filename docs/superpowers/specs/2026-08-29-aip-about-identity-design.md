# AIP About Identity Copy Design

## Purpose

Rewrite the About AIP copy so it presents the product's actual relationship to
open source without making the interface read like a simple rebrand. The copy
must remain accurate enough for competition review and license compliance.

## Chosen Positioning

AIP uses MIT-licensed DeepSeek-Reasonix as its primary engineering base and
draws on design practices from the GitHub open-source agent ecosystem. AIP's
own product work is described through observable responsibilities: task
understanding and confirmation, execution admission and permission boundaries,
failure diagnosis, factual verification, and evidence-led delivery.

The About view must continue to state that AIP is not an official
DeepSeek-Reasonix release and must direct detailed attribution to the open-source
notices. It must not claim that AIP incorporates source code from unnamed agent
projects when the repository cannot substantiate that claim.

## Visible Copy

The simplified Chinese meaning is:

> AIP 以 MIT 许可的 DeepSeek-Reasonix 为主要工程基座，并参考 GitHub 开源
> Agent 生态的设计与实践持续开发。AIP 重点重构了人与模型的任务理解确认、
> 执行准入与权限边界、失败诊断、事实验证和证据化交付，使开源执行能力服务于
> 完整的人-AI协作流程。AIP 不是 DeepSeek-Reasonix 的官方版本，完整来源与
> 许可证见开源声明。

English and Traditional Chinese copy must preserve the same claims rather than
introducing stronger claims in translation.

## UI And Version Scope

- Keep the existing About layout, upstream commit, and MIT license facts.
- Replace only the distribution and feature paragraphs in `AIPCopy.ts`.
- Continue deriving the displayed AIP version from build metadata; do not
  hardcode Alpha.8 in frontend copy.
- The change belongs to the Alpha.8 candidate. Desktop and CLI are promoted
  together only after their versions and hashes are verified.

## Verification

- Add a frontend copy contract covering all three locales.
- Assert that the copy names DeepSeek-Reasonix as the primary engineering base,
  identifies AIP's concrete product responsibilities, and retains the
  non-official attribution.
- Assert that the copy does not use unsupported language claiming source-code
  integration from unspecified agent projects.
- Run the focused frontend test, frontend build, `git diff --check`, and the
  existing visible-brand scan before producing a new candidate package.

## Out Of Scope

- No About-page layout redesign.
- No change to licenses or `OPEN_SOURCE_NOTICES.md` factual attribution.
- No automatic updater or silent installation.
- No claim that Alpha.8 is a completed release before its release gates pass.
