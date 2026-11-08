# AIP 连续工作流程修复记录

日期：2026-09-21。基线：`88209915543bc75018519a290571cb3083a60432`。

## 本轮范围

对照“工作层自由，交互层与用户对齐”，修复现有对话、确认、执行、验收与后续对话之间的断点。不新增运行时、权限系统、Sandbox 或语言专属规则。本记录不代表 V1 完成或已发布。

| 原问题 | 本次改变 | 行为证据 |
|---|---|---|
| 用户确认后再次调用模型，已展示的理解可能变化 | 完整方案的确认直接接受保存的契约；真正未回答的问题不能被通用确认清除 | Provider 确认、重启和幂等测试；CLI 确认仅一次模型调用 |
| 确认与后续答复丢失附件，编辑重发误关联旧问题 | 保存附件身份；确认和问题答复携带对应输入；普通编辑重发不冒充旧问题答复 | CLI 附件确认、Provider 历史持久化、Desktop 前端测试 |
| 后续聊天不知道工作实际完成到哪里 | Host 从现有 Run、Acceptance、Delivery 记录生成临时上下文；按会话和工作区隔离 | `TestAuthorizedExplorationReachesExecutionAsObservations`；上下文刷新而非持久化第二份状态历史 |
| 可选插件被拒绝或启动失败导致无关工作全部停止 | 保留权限裁决，记录插件不可用事实，执行层继续使用可用工具 | 插件拒绝、HTTP 故障、取消、进程启动失败测试 |
| 实现已结束但验收失败，只能反复验证同一个候选 | 同一 Run 创建新的实现 Attempt；保持任务与权限，保留旧候选；验证服务暂时不可用仍走原验证恢复路径 | `TestFailedAcceptanceContinuesImplementationInSameRun`；恢复测试 |
| 验收失败无法进入现有修复诊断 | 两次失败后，在第三次实现前调用现有隔离诊断；提供实际失败详情而不只是条件名称 | `TestTwoFailedAcceptancesRequireDiagnosisBeforeThirdImplementation`；`TestAcceptanceDiagnosisReceivesObservedFailureNotOnlyConditionName` |
| 历史候选的验收结果可能显示成新尝试的结论 | 历史结果按所属 Attempt 加载；展示其来源，不给当前未验收工作套用旧结论 | `TestRepairInspectionDoesNotAttributeOldAssessmentToNewAttempt` |

这些行为使用既有记录、执行循环和诊断机制。没有把模型自己说“完成”变成验收事实，也没有扩大插件授权。

## 验证结果

- `go test ./internal/aip/... ./cmd/aip/... -count=1 -timeout=5m`：通过，覆盖 AIP 包和 CLI 集成测试。
- `go vet ./internal/aip/... ./cmd/aip/...`：通过。
- Desktop 独立 Go module 的 `go test ./... -count=1 -timeout=3m`：通过。
- `node --test desktop/cmd/aip-desktop/frontend/app.test.cjs`：16/16 通过。
- 工作区目录别名使用 `os.SameFile` 比较；新增符号链接子测试在当前 Windows 环境因缺少创建链接权限而跳过，不计作行为通过。
- 上述关键断点已先观察失败测试，再修改生产逻辑。独立审查发现的历史验收归属和诊断详情问题也经过失败回归。
- `git diff --check`：通过；存在仓库已有换行策略导致的 CRLF 提示，不是 diff 错误。

这是 Mock 模型与本地集成验证，不是新一轮付费 DeepSeek 评测。未重新启动安装版 Desktop 做人工/视觉验收，未运行整个历史仓库的全量测试。

## 尚未解决

1. 执行中直接提交纠正、修改当前任务目标并让当前 Run 正确接纳修订的通路尚未接好。不能把“确认不再漂移”宣称为完整的动态语义对齐。
2. 项目整体快照的复制开销和符号链接处理仍需单独处理，本轮没有修改。
3. 本地确定性测试不能证明真实模型在所有自然表达、附件和环境组合下可靠工作。
4. 历史记录新增了可选附件身份字段；新代码读取旧记录的路径有覆盖，旧二进制回读新记录不属于已验证的回滚承诺，发布时需验证。

## 交付状态

源码和测试已修改；未构建安装包、未覆盖桌面安装、未提交或推送 GitHub。保留现有 `output/` 数据。

生产代码本轮增加 390 行、删除 96 行，净增加 294 行（不含测试和本记录）。增加主要用于现有事实回传、附件连续性和历史结果关联；不以增删行数作为架构完成证明。
