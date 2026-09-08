# AIP 产品入口 P1 阶段结果

日期：2026-09-08  
分支：`aip-clean-core-design`  
实现基线：`0d74b360e2ce45e3c1e9e19825c0c9bc0c307a22`

## 结论

P1 已建立可实际编译和运行的 AIP 开发命令入口。该入口直接组装 AIP
`TurnHost`，不构造或调用旧 `Controller`、`boot.Build`、旧恢复策略、Desktop、
ACP 或 serve 产品流程。它不是当前已安装 Desktop 的替代版本，P2-P5 也尚未
因此完成。

## 本阶段接管的责任

- AIP app root：统一组装模型、Interaction、Authority、Execution、Work、
  Outcome 与 Presentation；删除 `cmd/aip` 内的重复组装实现。
- Parent conversation：按 ConversationID 持久化公开历史、当前理解和
  RequestID-to-RunID 关联；不同会话可在同一 Host 内并行。
- Activity control：按 Run 持有临时取消句柄和执行租约；权威状态仍从 Work
  Store 读取，不在 Host 中复制 Run 状态。
- Approval：沿用 `permission.Policy` 作为唯一规则求值器，AIP 只持有相关的
  待决动作；跨会话、过期和错误请求不能放行。
- Outcome query：Run、Verification、Delivery 从已认证记录重新投影。修复了
  Delivery 候选未链接进 Run、导致重启后查询丢失候选的持久化缺陷。
- Development CLI：提供 create/open conversation、turn/confirm、subscribe、
  approval、stop/cancel/continue、status/candidate/history 和版本身份。

## 行为证据

编译后的 `aip.exe` 使用本地 OpenAI-compatible 脚本 Provider 完成以下黑盒场景：

- 普通聊天只有一次 Provider 请求，不创建 Run；第二进程可读取同一历史。
- 项目外 Word 附件先由 Interaction 检查，再创建 Run；候选被修改，源项目不变。
- 两个独立会话的 Provider 调用真实重叠；并发场景连续运行三次通过。
- 实际 PowerShell 长命令被停止后，Run 进入 blocked；第二进程在同一 Run
  继续并完成。错误会话无法接管该 Run。
- Ask 动作产生一次审批；错误会话回复被拒绝，正确回复恢复同一个工具调用。
- 审批请求在等待前持久化工具、目标路径、所需能力和动作摘要；事件无法落盘时
  工具调用立即失败，不进入不可见的无限等待。
- 当前理解确认前没有 Run；确认当前 UnderstandingID 后才开始工作。
- Clarify 请求重试保持原 TurnID；会话正文先落盘但元数据未提交时，重启从已
  提交 turn 重建正文，不接受内存中的假提交。
- status/candidate 从持久化 Outcome 读取，不依赖上一次进程的内存 Receipt。
- 同一 RequestID 的并发提交只产生一个 Run；Run 内的认证请求指纹拒绝同 ID
  不同输入，且崩溃后恢复已提交 Run 时不再调用模型。
- Attempt 关闭和恢复的跨文件崩溃窗口以 Run 为提交权威；重启完成原转换，
  不制造新 Attempt。初始 Run 在执行租约内发布，验证恢复在候选与证据检查后
  才恢复 running。
- stop、cancel、continue、status 与 candidate 全部绑定 ConversationID；cancel
  会先停止活跃执行，再提交同一 Run 的 cancelled 终态。

执行结果：

- `go test ./internal/permission ./internal/aip/... ./cmd/aip -count=1`：通过。
- 编译 CLI 的 8 个黑盒测试：通过。
- 并发 CLI 黑盒 `-count=3`：通过。
- 并发、去重、取消、恢复、租约和审批组合回归 `-count=3`：通过。
- 命令审批、凭据遮蔽与相关性组合回归 `-count=10`：通过。
- `go vet ./...`：通过。
- `git diff --check`：通过。
- `cmd/aip` 生产依赖对旧 `control|boot|recovery|cli|desktop|acp|serve`：零命中。

完整全仓命令为 `go test -p 2 ./... -count=1 -json`。原始收据保存在被 Git
忽略的 `artifacts/aip-p1-full-test-20260908-final5.json`，共 32,949 行，
SHA-256：
`CA6B92E0C78A7ACCFB2C4983CD9607822B01BC7800D94406960875B2A888F556`。

全仓退出码为 1，不能写成全绿。收据包含 11 个测试失败和 4 个包级汇总失败：

- `internal/installsource` 1 项、`internal/remote/workbench/files` 1 项、
  `internal/repair` 8 项：Windows 当前账户缺少创建符号链接权限，错误均为
  `A required privilege is not held by the client`。
- `internal/remote` 1 项：OpenSSH `ssh -G included-box` 返回 exit status 255。

四组失败已分别定向复现。P1 没有修改这些包，因此本阶段不通过放宽安全行为、
删除测试或伪造 skip 来掩盖；它们仍是发行前必须在合适 Windows/SSH 环境关闭
或明确解释的既有环境门槛。

## 增量审计

P1 六个实现提交的生产代码变更为新增 1,848 行、删除 160 行，净增 1,688 行；
测试和文档不计入。新增代码主要是明确的会话存储、事件、活动控制、审批和 CLI
协议，不包含完整旧 Controller 包装器。

独立复审后的稳定化增量新增 1,562 行、删除 140 行，净增 1,422 行生产 Go 代码。
该增量没有新增 Agent、状态机、权限框架或 Sandbox；它把会话串行提交、请求
指纹、Run 提交权威、审批动作事实、参数身份和 Conversation 绑定收回已有
Owner。独立复审提出的可复现问题均先由对应边界测试复现，再在现有
Interaction、Work、Authority、Host、Tool 或 Secrets Owner 内修复；最终复审
结论为没有剩余可复现 P1 阻塞项。

默认模型调用没有增加分类调用：普通聊天仍为一次 Interaction Provider 请求；
状态查询、停止、继续控制和历史读取本身不调用模型。Run 仍使用既有执行与独立
检查调用，P1 只接通入口、身份、事件和控制。

退出生产热路径的旧责任：

- `cmd/aip` 的命令内 Compose 与 help-only 占位入口。
- Host/Provider 对首个 ConversationID 的永久绑定和全局会话串行锁。
- CLI 调用者自行持有状态、批准相关性或从进程内 Receipt 推断候选的需求。

## 尚未迁移

- P2：动态验证、候选应用到源项目、应用冲突与中断恢复。
- P3：正式旧 CLI/TUI 与 Desktop 本地会话、编辑重发、模型切换、Goal 和 UI
  投影的整体接管。
- P4：ACP、Remote 与 serve 协议入口接管及旧生产策略退出审计。
- P5：日常启动方式、Windows 构建/安装、快捷方式与新终端一致性、真实模型
  回归和候选发行。

因此本报告只证明 P1 的 AIP 开发入口闭环，不宣称已安装产品或全部
AIP/Reasonix 融合完成。
