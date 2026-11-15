# AIP 本地 Interaction 闭环阶段结果

完成日期：2026-09-07
分支：`aip-clean-core-design`
起始基线：`2d6c24abd4944320a92acfd48f55885c43c90c4f`

## 阶段结论

本地源码中的 AIP Interaction 切片已经闭环：普通聊天、真实只读探索、
单问题澄清和 Run 入场由同一个 `TurnHost` 编排。项目文件和显式外部附件
先通过同一 Authority Governor 核验，再由现有文件/文档能力读取；探索不
创建 Run、Attempt、Candidate、Harness 或持久状态。

这不是已安装产品完成声明。Desktop、CLI、ACP、旧 Controller、权限档位
编译和跨进程父会话尚未迁移，当前安装包和 GitHub 发布版没有在本阶段更新。

## 被替代的生产责任

- AIP Interaction 与 Execution 不再调用完整 `agent.Agent.Run`；二者共同
  使用只处理 Provider、消息配对、工具 Gate 和工具执行的 `RunProtocol`。
- 删除了 AIP Interaction 私有的单轮 `complete` 路径。普通聊天仍为一次
  Provider 调用；探索按实际工具轮次增加调用，没有额外分类模型。
- `Decider` 不再只接收字符串，而接收本轮关联 ID、已登记输入和同一
  Governor 签发的临时只读 Grant。
- 输入路径在 `RegisterInputs` 打开和散列内容以前核验 READ_LOCAL；向模型
  提供正文以前另行核验 DISCLOSE_TO_MODEL。
- Turn Grant 不可持久化、不可写、不可执行进程、不可联网，也不能和 Run
  Grant 混用。现有 Run Grant 的持久格式未改变。

旧 `Agent.Run` 仍存在并服务尚未迁移的旧产品入口。它不是本地 AIP 切片的
调用路径，但也不能据此宣称整个产品已经完成所有权切换。

## 行为证据

新增确定性行为覆盖：

- `explore` 和 `clarify` 合法返回且状态目录为空；
- 任意名称项目文件通过 `ls` 和 `read_file` 真读取，源文件保持不变；
- 项目外精确文本和 DOCX 通过 `inspect_artifact` 真读取，无 Shell；
- READ_LOCAL 不会隐含 DISCLOSE_TO_MODEL，缺披露时 Provider 调用数为 0；
- Run 缺少明确工作区时在状态和 Candidate 发布前停止，不会把进程启动目录
  悄悄当作用户项目；
- 图片保留在结构化 image channel；损坏或无可用提取能力的 PDF 被说明为
  能力/格式事实，不再归因为隐藏 evidence path；
- 模型在读取后提交 `chat` 时，AIP 按实际行为记录为 `explore`；
- 理解标识绑定目标、结果、边界和输入身份；过期确认在调用模型前拒绝，
  确认轮更改目标不能进入 Run；
- 用户自由纠正会产生新理解标识，旧标识失效；
- 两个独立父会话用 barrier 证明可同时进入 Provider，没有全局交互锁；
- 混合终结/工具批次零执行，缺 Gate 零执行，取消后的迟到终结不提交；
- 原有同 Run 恢复、Attempt、第三次写入前事实诊断、候选隔离和
  Verification/Delivery 分离回归保持通过。

文本层 PDF 的条件测试在当前 Windows 环境跳过：本机现有提取链没有成功
提取最小测试 PDF。已有 bounded extractor 单元测试通过；本阶段没有安装
依赖、增加固定 Python 规则或把跳过记成真实提取成功。

## 验证结果

通过：

- `go test ./internal/agent -run '^TestProtocol' -count=1 -v`
- `go test ./internal/aip/authority ./internal/aip/interaction ./internal/aip/host -count=1`
- `go test ./internal/aip/e2e -run '^Test(NewRunWithoutExplicitWorkspace|Interaction)' -count=1 -v`
- `go test ./internal/aip/... ./cmd/aip -count=3`
- `go test ./internal/agent ./internal/tool/builtin -count=1`
- `go vet ./internal/agent ./internal/aip/... ./cmd/aip`
- `go vet ./...`
- `git diff --check`

`go test ./...` 已执行但未全绿。AIP、Agent、Control、ACP 和绝大多数包通过；
失败包括旧 CLI statusline 测试、OpenSSH 配置依赖，以及 Windows 当前进程
没有创建符号链接权限导致的 installsource、remote files 和 repair 测试。
OpenAI 重连测试在全仓运行中失败一次，单独重复 3 次均通过。上述失败文件
均不在本阶段 diff 中，没有为报表改动它们。

`go test -race ./internal/aip/... ./cmd/aip` 未运行成功，因为当前 Go 环境未
启用 CGO。并发行为由 barrier 测试覆盖，但这不等价于 race detector。

## 增量审计

- 生产代码相对起始基线新增 740 行、删除 98 行，净增 642 行；其中 256 行
  是同时替换 Interaction 与 Execution 旧调用的共享协议原语。测试与文档
  不计入该数字。
- 新增一个共享协议原语；没有新增 Agent、Sandbox、权限框架或持久状态机。
- 持久任务状态仍只由 Work/State/Outcome Governor 与 Store 管理。
- Turn Authority 只存在于当前调用内，JSON 持久化会被拒绝。
- 默认普通聊天模型调用数不变，仍为 1。
- 本阶段未执行付费真实模型实验；所有新行为证据来自脚本 Provider 加真实
  文件、解析器、Authority、Gate 和 Host 代码。
- 本阶段未修改安装版、Desktop、版本号或远程发布。

## 后续边界

下一项仍是产品入口审计中的唯一权限档位编译，而不是直接套接 Desktop。
在真实 Composition Root、通用 Harness、AIP 会话事件和控制动作迁移以前，
不能声称完整 AIP 产品已经替代旧 Controller。
