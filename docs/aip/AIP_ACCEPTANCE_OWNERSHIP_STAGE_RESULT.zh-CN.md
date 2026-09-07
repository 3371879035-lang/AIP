# AIP 验收所有权先决修正：2026-09-07

## 范围与结论

基线提交：`99535d9449460044f2c8fcd1badd181cb2d5a1f0`。

本轮执行产品入口收束路线的第 4 项前置审计，发现通用 Harness 接入前必须
修正验收裁决本身。修改现有 Outcome Governor 和 Host 的验证证据输入，
没有新增 Agent、权限策略、Sandbox、执行路径或模型调用。

这不是完整通用 Harness，也不是最终桌面版。当前 Compose 仍需显式注入
Harness；本轮没有更改桌面安装、CLI 启动入口、版本号或 GitHub。

## 先失败，再修正

1. `TestAcceptanceCoversConfirmedContract`：基线九个子场景中七个真实失败。
   无关检查通过、遗漏目标或边界、把失败标为 optional、冲突结果、不可用
   结果和重复 Finding ID 都有反例。基线甚至把无关命令通过判为 verified。
2. `TestVerificationRetryUsesFreshFindingsAndPreservesHistory`：基线第一次
   验证失败后，第二次通过仍为 blocked，因为同一 Attempt 的旧失败混入
   新验收。修正后保持同一个 Run、Attempt 和候选，并保留原来的失败验收。
   扩展用例同时证明：本轮遗漏的检查不能使用上轮通过记录补齐。
3. 独立审查发现附加 safeguard 的可选失败与必需通过项顺序影响结论。
   `TestAcceptanceAdditionalSafeguardsAreOrderIndependent` 的两个正序
   子场景先失败，倒序通过。现改为收集完整必需条件并汇总全部观察后裁决。

## 唯一裁决来源

- 验收范围来自已确认契约的可观察结果、约束和非目标；检查器遗漏它们或
  将其标为 optional，不会减少验收范围。
- Finding 的 Condition 引用契约中那一条已确认条件的原文，不做关键词
  分流或语言/框架推断，也不要求用户使用固定提示词。附加诊断不能替代
  缺失的目标证据。未来检查计划仍需要验证其方法确实能证明对应条件。
- 同条件的观察按 fail > unavailable > pass 汇总。不同检查 ID 可以
  指向同一条件；同一批次重复 ID 被拒绝。
- 缺证据形成 unavailable，仍允许标明局限的部分验证或未验证候选交付。
  已明确失败的必需检查阻止完整完成。
- 新验收只使用本批 Harness 观察及同一封存候选的非 Harness 事实。
  历史 Evidence、Acceptance 不删除，历史声明也不追溯改写。

删除/替代的旧责任：返回的 `Required` 通过项计数不再定义任务覆盖范围；
历史检查全量累加不再定义本轮验证结果。状态权威数量没有增加。
生产 Go 代码仅三个文件变化：新增 68 行、删除 13 行，净增 55 行（含注释）；
没有增加公共类型或更改历史收据格式。

## 验证

- 最终 AIP 相关回归：15 个包通过，零失败。
- 九个契约覆盖子场景、四个顺序组合、两个验证恢复子场景，独立审查各运行
  三次通过；审查范围内无剩余 P1/P2。不是全仓架构正确性证明。
- 根目录 `go vet ./...` 和 `git diff --check` 通过。
- AIP 回归有七个明确跳过：五个符号链接相关测试、依赖本地提取能力的 PDF
  测试、真实模型测试。本轮没有付费模型调用，不把这些跳过计入行为证明。
- 最终 AIP 原始日志：`artifacts/acceptance-ownership-20260907/aip-final.jsonl`。
  SHA256：`E144CDB71C00DDEDAC013A3412908A4FE1A8058AFB7CB61D7C7892E14B4732EE`。

全仓 `go test ./... -p 2 -count=1 -timeout=5m -json` 已退出，退出码 1：
111 个包通过，5 个包失败，6 个包没有测试。与审查修正并行运行，全仓中
AIP 的最终代码另以上面的 `aip-final.jsonl` 完整复验。

| 失败包 | 已观察到的失败 | 归因状态 |
| --- | --- | --- |
| `internal/installsource` | `TestApplyLocalSkillLinkMode` | Windows 缺少创建符号链接权限 |
| `internal/repair` | 8 个符号链接恢复/校验测试 | Windows 缺少创建符号链接权限 |
| `internal/remote/workbench/files` | `TestResolveRelRejectsSymlinkLeaf` | Windows 缺少创建符号链接权限 |
| `internal/remote` | `TestSSHConfigAliasesIncludeImportedFiles` | SSH 配置导入失败，根因尚未确认 |
| `internal/provider/openai` | `TestStreamCancelDoesNotReconnect` 超过 5 分钟 | 栈停在 httptest.Server.Close 等待活动连接；需继续区分测试清理与实际连接生命周期问题 |

流式取消测试隔离单次复跑通过，但 `-count=3 -timeout=45s` 再次超时，
停在同一清理路径。因此不能按偶发通过关闭，也没有跳过测试、强制关闭
连接来掩盖根因或修改 Provider 的生产取消行为。

全仓日志：`artifacts/acceptance-ownership-20260907/go-test.jsonl`。
SHA256：`690A62B4411BC70A660423CCE0A6FC9A9DB20BE81D02C7584F50D2A34591CFEA`。

## 仍未关闭

通用 Harness 的检查计划、真实机械执行和语义证据质量仍需产品化。仅匹配
条件名称不证明检查方法足够，也不能防止检查器本身报告错误。
产品会话事件/动作/持久化、CLI/ACP/Desktop 切换和安装验收仍在后续路线中。
本轮没有证明此前截图中的附件读取、多会话 UI 或桌面停止问题已解决。
下一次工作需先定位可复现的流式取消阻塞，再推进通用验证与产品入口，
不能将本检查点标为稳定发行版。

后续诊断（2026-09-07）：流式取消阻塞已完成客户端生命周期与测试服务器
通知的对照定位，见 [流式取消测试阻塞诊断](AIP_STREAM_CANCEL_DIAGNOSIS.zh-CN.md)。
只修正测试观察与收尾，不修改 Provider 生产取消逻辑；本页历史回归结果保留。
