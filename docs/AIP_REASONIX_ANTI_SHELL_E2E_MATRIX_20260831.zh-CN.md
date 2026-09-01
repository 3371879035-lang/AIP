# AIP / Reasonix 反套壳 E2E 矩阵

日期：2026-08-31
基线 HEAD：`5590d917f9e503224fc54f285dc74d121fd2a148`
测试目标：验证产品所有权，不验证特定模型文案、语言、框架或命令形式。

## 基线失败命令

```powershell
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test `
  ./internal/aip/contract ./internal/aip/graph ./internal/aip/native ./internal/control `
  -run 'Ownership' -count=1
```

基线结果：失败，且已稳定复现以下所有权缺陷：

- `AIPRunStatus` 没有独立 Run/Delivery/Verification 状态轴；
- `AuthorityEnvelope` 没有统一 profile、独立 capability 和显式 input artifact；
- `RunSnapshot` 不持久化 Authority 与 Evidence 关系；
- `.aip/attachments` 中的用户显式输入被 AIP 自己拒绝；
- 一次 Attempt 失败被提升为 `needs_human_review`；
- Worker `ready/done` 在 Harness 未验证时仍可保留 ready；
- AIP 引用文件在 Host Authority 裁决前就被拼进模型上下文；
- `AIPRunRequest` 不携带 UI Authority profile 和同 Run 恢复身份；
- 默认交付泄漏 Host/Harness/Candidate/Checker 和内部错误码。

## 验收映射

| # | 反套壳行为 | 可执行测试 | 基线 |
|---|---|---|---|
| 1 | 用户指定项目外 Word/附件可作为当前任务输入 | `native.TestOwnershipE2EExplicitUserInputSurvivesAIPAuthority`；`control.TestOwnershipE2EAIPReferenceIsNotDisclosedBeforeHostAuthority` | 失败 |
| 2 | UI 权限与实际 Worker/Sandbox 权限一致 | `contract.TestOwnershipContractAuthoritySeparatesCapabilitiesAndInputs`；`control.TestOwnershipContractRunRequestCarriesProfileAndResumeIdentity` | 失败 |
| 3 | 缺环境 blocked，恢复后继续同一 Run | `contract.TestOwnershipContractRunStatusHasIndependentAxes`；`control.TestOwnershipContractRunRequestCarriesProfileAndResumeIdentity`；恢复场景将在生产迁移时扩展为 journal round trip | 失败 |
| 4 | Attempt failed 不等于 Run failed | `native.TestOwnershipE2EAttemptFailureDoesNotTerminateRun` | 失败 |
| 5 | 两次同类失败后第三次写前重新诊断 | `native.TestRunNodeExecutorUsesDiagnosedLocalRepairThenStopsThirdRepeatedFailure`；`graph.TestSecondFailureRequiresConsistentRepairScope`；`graph.TestSecondFailureFallbackCannotAuthorizeFinalCodeAttempt` | 通过 |
| 6 | 用户纠正后旧理解不得冻结/执行 | `native.TestTaskFreezerRecompilesTypedL1CorrectionBeforeFirstFreeze`；`native.TestTaskFreezerStopsAfterSecondTypedL1CorrectionWithoutFreezing` | 通过 |
| 7 | Worker done 不能覆盖 Harness/Checker | `native.TestOwnershipE2EWorkerDoneCannotOverrideMissingVerification`；`native.TestWorkerRunManifestRecordsEvidenceAndFalseCompletion`；`graph.TestValidateClaimSetRequiresHarnessAndCheckerForVerifiedClaims` | 主路径失败，证据校验通过 |
| 8 | Worker 请求权限不能自我扩权 | `graph.TestMethodPlanCannotCreateGovernanceAuthority`；现有 Authority 范围越界测试 | 通过局部边界；待统一 profile 后重跑 |
| 9 | READ_LOCAL / DISCLOSE_TO_MODEL / SEND_TO_NETWORK 独立 | `contract.TestOwnershipContractAuthoritySeparatesCapabilitiesAndInputs`；`control.TestOwnershipE2EAIPReferenceIsNotDisclosedBeforeHostAuthority` | 失败 |
| 10 | 默认简洁 AIP Presentation，内部词仅进详情 | `native.TestOwnershipE2EDefaultPresentationHidesInternalRuntimeLanguage` | 失败 |
| 11 | Checkpoint 恢复完整 AIP 工作状态 | `graph.TestOwnershipContractRunSnapshotPersistsAuthorityAndEvidence`；既有 `TestGraphExecutorRestoreRunSnapshotRestoresCandidateAndLedger` | Authority/Evidence 失败，Candidate/Ledger 通过 |
| 12 | 独立 Run 并发，同工作区写不覆盖 | `control.TestOwnershipE2EIndependentControllersCanRunConcurrently`；`workspacelease.TestIndependentWorkspacesDoNotBlockEachOther`；`workspacelease.TestLeaseWaitsForLastRun`；`desktop.TestParallelDesktopTabsPersistCompleteTranscriptsAcrossReload` | 现有底层性质通过；真实 Desktop 双 Run 场景仍需回归 |
| 13 | Mock Worker 替换 Reasonix 后治理语义仍成立 | Worker/Harness/Authority/claim tests 的 scripted Worker 组合；最终增加完整 Host fixture | 局部通过，主路径由 #2/#7/#11 阻塞 |

## 已通过的既有性质

以下命令已在本基线重新执行并通过：

```text
native:
  TestRunNodeExecutorUsesDiagnosedLocalRepairThenStopsThirdRepeatedFailure
  TestTaskFreezerRecompilesTypedL1CorrectionBeforeFirstFreeze
  TestTaskFreezerStopsAfterSecondTypedL1CorrectionWithoutFreezing
  TestRunNodeExecutorHarnessOwnsVerifiedSignal
  TestWorkerRunManifestRecordsEvidenceAndFalseCompletion

graph:
  TestSecondFailureRequiresConsistentRepairScope
  TestSecondFailureFallbackCannotAuthorizeFinalCodeAttempt
  TestValidateClaimSetRequiresHarnessAndCheckerForVerifiedClaims
  TestMethodPlanCannotCreateGovernanceAuthority

workspacelease:
  TestIndependentWorkspacesDoNotBlockEachOther
  TestLeaseWaitsForLastRun

desktop:
  TestParallelDesktopTabsPersistCompleteTranscriptsAcrossReload
```

## 解释边界

- 已通过的局部测试不能抵消主路径失败。
- “两个 Controller 可并发”不能证明当前 Desktop 双 Run 体验无缺陷；它只排除了进程级 AIP Host 全局锁。
- “FalseCompletion 被记录”不能证明用户界面不会显示完成；主路径测试仍然失败。
- “Candidate/Ledger 可恢复”不能证明恢复了 Authority、Evidence 和原 Run 身份。
- 所有权测试全部通过前，不得宣称完成融合。

## 迁移后闭环（2026-09-01）

基线失败记录保留在上文，不使用迁移后结果覆盖问题来源。当前生产路径的所有权闭环为：

- 用户显式文件和目录先登记为 `AuthorityInput`；本地读取、模型披露和联网不再是同一个隐式能力。
- `保护 / 自动 / 完全访问 / 自定义` 只编译一份 `AuthorityEnvelope`；Worker、MCP、Shell 与 Sandbox 只消费该结果。
- 普通 Builder 与 Method Builder 均接收同一份 Authority 及 Host 行动决策端口，不再因 L2 分解丢失权限语义。
- Reasonix Worker 只提供执行事实和候选结果；Run 终态、Verification、Delivery 与默认用户展示由 AIP 单独投影。
- 阻塞恢复重开同一个持久 Run，恢复 Authority、Attempt ledger、Checkpoint 和 Evidence 关系，不从聊天文案重建任务。
- Desktop 的两个独立标签页可同时进入各自 AIP Host；同工作区冲突写入仍复用现有 workspace lease。
- 外部 Tool/MCP 可从 Reasonix 现有 registry 复用，但不能因已安装或 Worker 自行请求而越过 AIP Authority。

当前反套壳验证命令：

```powershell
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test `
  ./internal/aip/contract ./internal/aip/graph ./internal/aip/native ./internal/control `
  -run 'Ownership' -count=1

& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test . `
  -run '^TestDesktopIndependentTabsEnterIndependentAIPHostsConcurrently$' -count=1
```

第二条命令在 `desktop/` 模块执行。完整回归结果仍以发行时的实际命令输出为准。
