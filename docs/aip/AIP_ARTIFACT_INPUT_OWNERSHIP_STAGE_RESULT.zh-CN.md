# AIP 任务输入 Artifact 所有权阶段结果

## 结论

本阶段把“用户明确交给任务的文件”从对话文字或宽泛目录权限，
收束为 AIP 自己的精确任务输入。`TaskContractRevision` 保存文件身份与
SHA-256；`authority.Grant` 独立决定能否本地读取、能否向模型披露。

这不是 Word/PDF 补丁，没有增加扩展名、解析器、Python、命令或
evidence path 规则。

## Owner Transfer

- 新 Owner：Work Task Contract 独占“哪些精确文件是本任务输入”；
  Authority Grant 独占“哪些文件可本地读取/可披露给模型”。
- 退出责任：用宽泛外部目录或隐藏 approved-evidence path 代替显式用户输入。
- 保留实现：通用 `read_file` 工具、Authority Gate、认证记录、Candidate
  隔离、Provider/Session/Agent Loop。
- 权威数量：任务输入一份 Contract 事实，每个 Run 一份 Grant；
  Worker 不能修改两者。

## 行为证据

- 外部目录中同时存在任务文件与无关文件时，Run 可读取精确列出的文件，
  但同目录 sibling 仍被 Gate 拒绝并生成 CapabilityRequest 事实。
- 输入已登记但 Scope 没有授予该文件 `READ_LOCAL` 时，Host 在分配
  Run ID、创建 Candidate 或写入状态前停止。
- 精确文件 Grant 经认证序列化/恢复后仍不包含 sibling。
- Contract 持久化输入 ID、解析后绝对路径、显示名、媒体类型、大小与
  SHA-256；篡改路径或摘要无法通过认证恢复。
- 续跑前会重新读取并校验输入；字节变化会在新 Attempt 产生前停止，
  不会静默修订 Contract 或扩大 Authority。
- 本地可读但不可披露的输入不会出现在 Worker 模型提示中。

## 验证

- 六个核心包与 E2E 单次回归：PASS。
- `go test ./internal/aip/... -count=3`：PASS。
- `go vet ./internal/aip/...`：PASS。
- `go vet ./...`：PASS。
- `git diff --check`：PASS。

`go test ./... -count=1` 中所有 `internal/aip/*` 包通过。全仓未通过项仍位于
本阶段未修改的旧包：CLI 自定义状态栏刷新；Windows 非管理员进程无法
创建符号链导致 `installsource`、`remote/workbench/files` 和 `repair` 测试失败；
OpenSSH include 解析测试失败。本阶段没有为它们增加 AIP 特例。

## 代码与调用变化

- 生产代码：新增 353 行、删除 46 行，净增 307 行。
- 测试代码：新增 406 行、删除 4 行，净增 402 行。
- 实施计划：新增 11 行、删除 11 行。
- 默认模型调用变化：0。
- 新增 Agent、状态机、Sandbox、解析器、语言规则、命令白名单：0。
- 核心提交：`b57b253cf feat(aip): register exact task inputs`。

## 未完成边界

- Desktop、CLI、ACP 尚未将附件 UI 统一编译为 `InputSpec` 与同一份 Scope。
- Word、PDF、图片的文本/视觉理解尚未迁移；本阶段只解决输入身份和权限所有权。
- Terminal、Git、MCP/插件、并行 Run 调度和实际发行版产品 Shell 仍未迁移。
- 因此不宣称当前安装的 AIP 已解决 Word/PDF 或并行任务问题。

本阶段的最强准确声明是：**AIP Clean Core 现在能将用户明确提供的单个文件
注册为经认证的任务输入，并以独立精确 Authority 控制本地读取与模型披露。**
