# AIP Clean Core 第一条所有权纵切片结果

日期：2026-09-04
分支：`aip-clean-core-design`
基线：Reasonix `v1.19.5`（`34af76be3`）
验证提交：`664bb9b22`

## 结论边界

本阶段证明的是：**AIP 自己建立产品结构，并把 Reasonix 的模型执行、Agent Loop 和文件工具作为可替换的内部能力使用；第一条所有权受控纵切片成立。**

本阶段没有证明 AIP V1、Desktop、附件、并行任务、恢复、长期记忆或完整 AIP/Reasonix 融合已经完成。Alpha.11 仍是冻结的历史证据，不是 Clean Core 的运行时父层。

## 已形成的执行链

```text
用户输入
  -> AIP Interaction（显式 chat/run）
  -> AIP Task Contract / Run / Attempt / Authority
  -> 可替换 Runtime Port
       -> Mock Runtime，或
       -> Reasonix Agent Loop + read_file/write_file/edit_file
  -> AIP Evidence Ledger
  -> 独立 Harness
  -> AIP Acceptance / Run transition / Delivery
  -> AIP Presentation
```

Reasonix Runtime 只能返回工具动作、工具结果、文件变化、能力请求和 Worker 消息等执行事实。它不能返回或创建 `Run completed`、`Verification verified`、`Delivery delivered`、权限批准或用户任务含义。

## A-H 反套壳测试

| 场景 | 结果 | 证明内容 |
|---|---|---|
| A | PASS | Mock 修改候选后，只有 AIP 能依据独立证据完成 Run。 |
| B | PASS | Reasonix 原生 Agent Loop 通过同一 Runtime Port 和同一 Harness，源工作区不变。 |
| C | PASS | Worker 即使声称 `done, verified, completed`，Harness 失败时 AIP 仍记录 blocked/unverified。 |
| D | PASS | Worker 请求网络或越界写入只能形成事实，不能扩大已持久化 Authority。 |
| E | PASS | Chat 只调用 Provider 一次，不创建 Contract、Run、Attempt、Evidence 或 Delivery。 |
| F | PASS | 缺失结构化 disposition 时只做一次本地格式修复，然后诚实停止，不回退旧流程。 |
| G | PASS | Presentation 只读取 AIP 权威记录，不能接收 Worker 文本来提升状态。 |
| H | PASS | `cmd/aip` 组合根不依赖旧 `control/recovery/cli/serve/bot` 生命周期。 |

Mock 与 Reasonix Runtime 还通过同一共享合同；改变 Worker 成功话术与读写工具顺序后，AIP 的产品状态保持一致。A-H 与 Runtime Contract 连续运行 10 次通过，总耗时 51.724 秒。

## 真实模型烟测

测试默认跳过，只有设置 `AIP_REAL_MODEL=1` 才会产生付费调用。2026-09-04 获授权后仅运行一次，使用固定夹具、固定 Contract、固定 Authority 和固定 Harness，没有根据结果调参。

结果：`PASS`

- Provider 引用：`deepseek-v4-flash`（配置实例 `deepseek-flash`，OpenAI-compatible adapter）。
- 执行器模型请求：9 次；准入部分使用确定性 Decider，以单独检验真实 Reasonix Worker。
- Token：61,678；输入 55,630；输出 6,048；缓存命中 49,664；推理 2,510。
- Provider 报告的计量为精确值；测得流式总延迟约 38.010 秒。
- 配置价格估算：约 USD 0.002668。
- Harness：5/5 PASS，包括 JSON 可读、导出启用、目录正确、无关字段保留、源工作区未改变。
- 最终 AIP 状态：Run `completed`；Verification `verified`；Delivery `candidate`。
- 外部收据：`D:\AI编程项目\AIP-Clean-Core-evidence\real-model-smoke-20260904.json`。
- 收据扫描未发现 API Key、Authorization 或 Bearer 内容。

这次烟测只能证明一个真实模型样本成功，不能证明不同模型、不同任务或真实用户场景的泛化性。

## 代码边界与规模

相对干净 Reasonix `v1.19.5` 基线共涉及 72 个文件：

- 生产代码：新增 4,642 行，删除 13 行。
- 测试和夹具：新增 4,265 行。
- 设计、计划与 Schema：新增 2,106 行。
- 新增十个 AIP 产品包：interaction、work、authority、execution、host、state、outcome、presentation、recordauth，以及 Reasonix Runtime adapter。
- 现有成熟代码只在 Provider 协议层增加了通用 `RequiredTool` 传输契约；没有修改旧 Controller、Recovery、CLI、Serve、Sandbox 或 Agent Loop 的所有权逻辑。

依赖与目录门禁：

- `cmd/aip` 对 `internal/control|recovery|cli|serve|bot` 的依赖匹配数为 0。
- `internal/aip/adapter`、`internal/aip/native`、`internal/aip/graph` 均不存在。
- 未复制 Alpha.11 生命周期目录，未持有完整旧 `Controller`。
- 未新增 Sandbox、第三套权限系统、语言规则、专用命令白名单或额外 Agent。

## 验证结果

通过：

- `go test ./internal/aip/... ./cmd/aip -count=1`
- `go vet ./internal/aip/... ./cmd/aip`
- `go vet ./...`
- `git diff --check`
- AIP 依赖和禁止目录门禁
- 可选真实模型烟测一次

未通过但已归因的全仓基线测试：

- 本机回环 HTTP 测试收到 `502/EOF` 或超时，涉及 `provider/openai`、`provider/anthropic`、`provider/responses`、`agent`、`boot`、`tool/builtin`；清空代理环境变量后仍可复现。
- Windows 当前进程缺少创建符号链接的权限，影响 `installsource`、`remote/workbench/files` 和 `repair` 的 symlink 测试。
- `internal/remote` 的 OpenSSH include 测试返回 `ssh -G ... exit status 255`。

这些失败均位于未被 Clean Core 修改的上游能力或当前主机前提中；同一次全仓测试里所有 `internal/aip/*` 与 `cmd/aip` 均通过。没有为了得到绿色结果修改或跳过这些测试。

`go test -race` 未完成验证：当前 Windows Go 环境要求 CGO，但主机没有可用的 C 编译器。普通测试已通过，报告不声称 race 验证通过。

## 明确延期

以下能力尚未进入第一纵切片，也是下一阶段不能假装已经解决的部分：

- Desktop 主界面、安装包以及用户日常入口接入 Clean Core。
- Word/PDF/图片附件摄取与 `READ_LOCAL / DISCLOSE_TO_MODEL / SEND_TO_NETWORK` 产品授权。
- 多个独立 Run 并行和同工作区写入协调。
- blocked/resume、Checkpoint 恢复和连续 Attempt。
- 连续失败后的隔离诊断与反补丁循环。
- 用户理解纠正后的 Contract 新修订流程。
- 长期记忆、Skill、MCP 获取、多 Agent 和完整终端/插件迁移。

## Stop Conditions

本阶段没有触发预设 Stop Condition：没有替换 Sandbox、建立新权限框架、大改 Reasonix Agent Loop、增加语言专属规则，或把 UI 改名当作融合。全仓上游测试环境失败被保留为限制，没有扩大本次重构范围。

因此当前最强、也唯一准确的完成声明是：**AIP Clean Core 第一条所有权受控纵切片已经由 Mock、Reasonix-origin adapter、反套壳 E2E 和一次真实模型烟测共同证明。完整产品融合仍需后续迁移。**
