# AIP v1.0.0-alpha.2 第一轮验收记录

日期：2026-08-27
源码分支：`aip-v1-native-integration`
源码 revision：`d125e4d6fef9be0869402fd59ae86fa7f0e4ccf4`

本记录只陈述由源码、收据、命令退出码或构建产物支持的事实。模型的自述、一次任务的技术判断，以及研究假设的效果，均不是 AIP 技术成功证据。

## 当前结论

`AIP v1.0.0-alpha.2` 已完成第一轮软件收束，作为个人使用与比赛展示的 Alpha 构建交付。它基于 MIT 许可的 DeepSeek-Reasonix 源码继续开发，但作为独立修改发行版 `AIP` 发布，不是上游 Reasonix 的官方版本、模式或插件。

本轮的完成含义是：薄 L1、按需 L2、连续原生 Agent Loop、目录级授权、Harness 环境事实、按风险的 Fresh-Context Checker、诚实交付、L1 理解纠正、Windows 构建、便携包和回滚材料均已落地并回归验证。

统一记忆调用 MoE、强化学习、小模型兼容、自动 Skill、跨任务经验注入、反馈自优化和完整真实 HCI10 评测不属于本次构建完成条件；它们必须在此固定版本上作为后续独立实验进行。

## 用户可见的工作方式

```text
用户
  -> L1 人-AI 语义接口
  -> 父会话中的连续 Agent Loop
  <-> 按需 L2 方法支持
  -> Harness 真实证据
  -> 按风险启用 Fresh-Context Checker
  -> L1 证据化交付
```

### L1、理解对齐与交互

- `chat` 保持普通对话；`explore` 进行只读的软件想法或可行性探索；创建或修改软件工程走 `execute` 的 AIP 原生运行时。
- L1 是始终存在的对人责任，不等于每次额外调用一个模型。清晰、低风险任务可以直接形成任务契约并开始工作。
- 从零工程、复杂/高风险任务、真实语义歧义、权限扩大或不可逆行为会先以用户能理解的语言复述目标、边界、成功证据与不做什么；只有价值、范围、权限、验收或人工前提缺失时才提问，每轮最多一个问题。
- 用户对 L1 复述输入文字纠正后，Host 会在冻结前保留初始解释、将纠正作为同一任务的语义输入、运行一次独立的重新对齐，并再次请求确认。第二次仍有偏差时会诚实停止，不会冻结或开始写代码。
- 这条检查点是为了让用户发现并纠正模型的理解偏差。模型第一次是否理解正确不按 AIP 失败计分；AIP 的责任是不能丢失纠正、不能在确认前冻结、不能把纠正静默变成另一项任务。
- `InteractionPolicy` 仅控制本任务的解释深度、提问方式和交付组织，不进入 `FrozenTaskHash`、实现上下文、L2、Harness、Checker、权限或成功状态。用户明确提出的长期交互偏好只投影给 L1。

### 模型自主、L2 与权限

- `FrozenTask` 固定用户的目标、可观察结果、非目标、授权根和验收，不固定文件、命令、算法或实现方案。
- 父 Reasonix 会话承担连续 `AgentExecutionLoop`：模型在批准的项目根内自行读写、运行命令、观察结果和修正。旧 L3/Builder 字段仅用于读取历史收据，不再代表生产中的独立执行人格。
- L2 不是默认流水线。它仅在用户要求规划/调研、模型请求方法支持、高复杂度/高风险、明确能力缺口或重复且有意义的失败后启用。L2 使用同一模型配置但独立 Session、transcript 和 `ContextView`，只能调研、比较方案和发布只读方法建议。
- `AuthorityEnvelope` 授予目录根级权限；Host 继续拒绝禁止目录、全局安装、危险命令、未经批准的外部写入和隐藏验收读取。YOLO 只取消普通审批，不能绕过 AIP 的冻结目录、沙箱与危险操作边界。
- 候选代码最多连续保留三份。候选、方法和证据均未实质变化时，重复尝试会被拒绝。Docker、gamecore、网络或用户必须亲自启动的服务会标记为 `human-prerequisite`，不消耗实现 Attempt。

### 验证与交付

- Harness 是唯一可以产生环境事实和 `verified` 的主体。
- A0 且验收完全机械化时产生机械 Checker-skip 收据；A1 在机械证据不足时才启用 Checker；A2/A3/A4 使用隔离的 Fresh-Context Checker，A4 还需要用户接受。
- Checker 只读取冻结目标、实际 diff、产物和 Harness 证据，不能读取执行 transcript 或隐藏验收。
- 每个终态都有 L1 交付，包括成功、失败、取消、预算停止与人工前提缺失。从零创建按文件、模块、功能说明；修改既有工程按模块和可观察行为变化说明，不要求用户逐行核对代码。
- 交付区分已验证、部分完成、失败、未知和人工项，并说明理由、替代方案、风险、回滚与证据。没有有效历史样本时会明确说明不能给出可靠成功概率。

## 归因原则

每一项真实评测都必须按以下边界记录，不能把模型或环境问题归咎于 AIP：

| 类别 | 例子 |
| --- | --- |
| AIP 运行时问题 | 语义纠正丢失、确认前冻结、错误路由、Attempt 账本被绕过、越权、false-ready、隔离或状态丢失。 |
| 模型能力问题 | 在正确展示目标和证据后仍误解用户意图、选择了差的技术方案、无法写出可运行代码或无法从失败中改变方法。 |
| 环境或人工前提 | Docker、gamecore、网络、依赖、许可证、服务启动或用户授权尚未满足。 |
| 研究假设问题 | 记忆调用、MoE 或强化学习设计即使可运行，也未达到其研究目标。 |

只有第一类才是本 Alpha 需要直接修复的运行时缺陷。第二、三、四类必须保留证据并诚实交付，不能通过增加固定角色或隐藏 Prompt 规则伪装成已解决。

## 本轮源码检查点

| Revision | 已完成内容 |
| --- | --- |
| `272c555e` | 薄 L1、按需 L2、父会话 Agent Loop 与交互策略主体实现。 |
| `ae6c4f5b` | 支持仅创建新路径的隔离执行。 |
| `1e70d19f` | 清晰、范围受限的从零工程走直接路径，不被误判为高风险。 |
| `41b512f5` | 交付展示遵从 `compact|normal|detailed`。 |
| `d125e4d6` | L1 typed correction 在冻结前一次受限重对齐；交互评测记录理解对齐状态但不替模型理解质量打分。 |

## 免费回归

以下命令均在 `d125e4d6` 源码后成功结束：

| 验证 | 结果 |
| --- | --- |
| `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 12m` | 通过。 |
| `go test ./... -p 2 -count=1 -timeout 20m` | 通过。首次默认并发运行出现两个 Windows 临时文件/长路径瞬态失败；相同包单独通过，随后低并发全仓通过，未登记为 AIP 缺陷。 |
| `go vet ./...` | 通过。 |
| `cd desktop && go test ./... -p 1 -count=1 -timeout 30m` | 通过。 |
| `cd desktop/frontend && pnpm test:all` | 通过。 |
| `cd desktop/frontend && pnpm build` | 通过，bundle budget 通过；构建仅输出上游的 chunk-size 优化提示。 |
| `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs` | 通过：106 项 Node、5 份 PowerShell 合约、8 项 pytest 与 UTF-8 扫描均通过。 |
| `go run ./cmd/aip-interaction-eval -mode preflight ...` | 通过：准备 30 个隔离交互 trial，未启动 Controller、模型或 provider。 |
| `git diff --check` | 通过。 |

新增的 TaskFreezer 回归覆盖：首次理解发布、用户 typed correction、独立重新对齐、第二次确认后才冻结、第二次 typed correction 的诚实停止，以及用户选择“暂停本轮”时绝不冻结。

## Windows Alpha.2 产物

构建在独立干净 worktree 完成，未替换当前日常安装，也未终止任何已有 AIP 进程。

输出目录：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.2-20260827`

| 产物 | SHA-256 |
| --- | --- |
| `AIP.exe` | `d1f7660eb8dc68fc60aa4784e7809031f0dc881b7c90150dec1d6714794adce3` |
| `cli\aip.exe` | `6b266a5e2c5a8392ba57317d940d69f59027a2a93689a2ac44ac1ad1c10cadca` |
| `AIP-v1.0.0-alpha.2-windows-amd64-portable.zip` | `9b7fc7cc2cdbd4f143b7e52d8ac432da33635557cd69e24c6ab306859bc40860` |
| `AIP-before-alpha.2-active-install-rollback.zip` | `032e748eb081db880c12ee8f8740d5d3a17758bfec1574f104db8cf768b3f97b` |

构建工具链：Go `1.26.5`、Wails `2.12.0`、pnpm `11.19.0`、Windows `amd64`。`build-manifest.json` 记录便携包每个成员的大小和 SHA-256；`rollback-manifest.json` 记录未替换的旧安装快照。两份 ZIP 都已解压并逐成员复算哈希。

隔离启动验证：

- `cli\aip.exe help` 显示 AIP 命令面，而不是上游 Reasonix CLI。
- `cli\aip.exe smoke 004 --worker mock --checker mechanical --yes` 通过：Run ID `20260827T052055.162Z-97fd6215`，状态 `ready`，源 fixture 未修改，零 provider 调用。
- `AIP.exe` 使用独立 `AIP_HOME/AIP_STATE_HOME` 启动 12 秒后仍存活；测试进程随后仅由 smoke 自己关闭。

## 已知边界和后续实验

- 这是个人使用/比赛展示 Alpha，不承诺公众无监督可靠性。
- Alpha.1 曾完成一次普通新建 Python 工程的真实模型 smoke；Alpha.2 的本轮没有额外产生付费模型调用，因此不能把 Alpha.1 的真实模型结果冒充为 Alpha.2 的完整真实复验。
- 下一阶段的交互真实性评测应使用十类场景的真实模型 trial，分别报告模型理解、AIP 约束、环境前提和研究假设，而不是只报告通过率。
- 统一记忆调用 MoE 与强化学习仍需要独立冻结的实验契约和环境准备。它们只评价 AIP 是否诚实组织、执行、验证和交付，不要求证明研究假设正确。
- 小参数模型调度、强化学习泛化、自动 Skill、跨任务经验注入、反馈自优化和新的认知模块明确不属于第一版。

## 结论

第一版第一轮的可发布软件能力已经完成：AIP 在用户边界内让模型决定如何工作，同时把需求理解可见性、权限、真实验证、独立验收与面向人的交付保留为稳定责任。后续真实实验用于发现可复现缺陷并产生小版本修正，不能反过来把未验证的模型能力或研究效果宣传为 AIP 已有能力。
