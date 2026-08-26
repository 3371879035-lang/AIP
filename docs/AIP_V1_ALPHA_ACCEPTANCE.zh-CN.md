# AIP v1.0.0-alpha.1 第一轮验收记录

日期：2026-08-26
源码分支：`aip-v1-native-integration`
源码 revision：`41b512f5a8cd2b12ab71ffd3173758dc6b797ad0`

本记录只陈述已经由源码、收据、命令退出码或构建产物支持的事实。模型的自述不是技术成功证据。

## 当前结论

`AIP v1.0.0-alpha.1` 已完成第一轮软件收束，可作为个人日常使用和比赛展示的 Alpha 构建。它基于 MIT 许可的 DeepSeek-Reasonix 源码继续开发，但作为独立修改发行版 `AIP` 发布，不是上游 Reasonix 的官方版本、模式或插件。

本轮的完成含义是：薄 L1、按需 L2、连续原生 Agent Loop、环境事实验证、按风险的隔离验收、诚实交付、Windows 构建与回滚材料均已落地和验证。统一记忆调用 MoE、强化学习、小模型兼容、自动 Skill、跨任务学习和反馈自优化不属于此 Alpha 的完成条件；它们只能在此固定版本上作为后续实验进行。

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

### 路由与薄 L1

- `chat`：普通知识问答，保持普通 Reasonix 对话流程。
- `explore`：软件想法、可行性、模糊项目需求，只读探索，不直接写入工程。
- `execute`：创建或修改软件工程，进入 AIP 原生运行时。
- L1 是始终存在的对人责任，不等于每次额外发起一个模型调用。清晰、低风险的任务可以直接形成任务契约并开始工作。
- 从零工程、复杂/高风险任务、真实语义歧义、权限扩大或不可逆行为会先用普通语言复述目标、边界、结果和不做什么；只有价值、范围、权限、验收或人工前提缺失时才提问，每轮最多一个问题。
- `InteractionPolicy` 提供 `explore|execute`、`minimal|guided`、`expert|standard|foundational` 与 `compact|normal|detailed`。它只改变 L1 的提问和说明方式，不进入 `FrozenTaskHash`、实现上下文、L2、Harness、Checker、权限或成功状态。

### 模型自主与 L2

- `FrozenTask` 只固定用户的目标、可观察结果、非目标、授权根和验收；不固定模型选择的文件、命令、算法或实现方案。
- 父 Reasonix 会话承担连续 `AgentExecutionLoop`：模型在批准的项目根内自行读写、运行命令、观察结果和修正。旧 L3/Builder 字段仅为了读取历史收据保留，不再代表生产中的独立执行人格。
- L2 不是默认流水线。它仅在用户明确要求规划/调研、Agent 请求方法支持、高复杂度/高风险、明确能力缺口或重复且有意义的失败后启用。
- L2 使用相同模型配置但独立 Session、transcript 和 `ContextView`，只能调研、比较方案和发布只读 `MethodPlan` 或恢复建议；它不能写代码、扩大权限或宣布完成。
- `AuthorityEnvelope` 授予目录根级权限；Host 继续拒绝禁止目录、全局安装、危险命令、未经批准的外部写入和隐藏验收读取。YOLO 只取消普通 Reasonix 确认，不能绕过这些 AIP 边界。
- 候选代码最多保留并连续修正三份；候选、方法和证据均未发生实质变化时，重复尝试会被拒绝。Docker、gamecore、网络或人工操作尚未准备好时记录为 `human-prerequisite`，不消耗实现 Attempt。

### 验证与交付

- Harness 是唯一可以产生环境事实和 `verified` 的主体。
- A0 且验收完全机械化时产生机械跳过收据；A1 在机械证据不足时才启用 Checker；A2/A3/A4 使用隔离的 Fresh-Context Checker，A4 还需要用户接受。
- Checker 只读取冻结目标、实际 diff、产物和 Harness 证据，不能读取执行 transcript 或隐藏验收。
- 每个终态都会有 L1 交付，包括成功、失败、取消、预算停止和人工前提缺失。
- 从零创建时交付按“文件、模块、功能”说明；修改既有工程时按“模块和可观察行为变化”说明。正常交付不要求用户逐行核对代码；详细模式才额外提供可审计的位置和验证细节。
- 交付同时区分已验证、部分完成、失败、未知和人工项，并说明理由、好处、缺点、替代方案、风险、回滚和真实证据。没有有效历史样本时，会明确说明不能给出可靠成功概率。

### 记忆和偏好边界

- 当前任务的冻结事实、环境事实和公开结果可按职责投影；私有推理、执行 transcript 和隐藏验收不会跨角色共享。
- 第一版不自动注入跨任务经历，不自动生成 Skill/Plugin/Graph，也不自动把失败升级成长期能力。
- AIP 不自动询问反馈。用户明确提出例如“以后结果更详细”或“一次只问一个问题”时，才通过 Reasonix `TypeFeedback` 保存为 L1 的交互偏好；它不会修改代码选择、权限、测试、验收或 Checker 判断。

## 本轮源码检查点

| Revision | 已完成内容 |
| --- | --- |
| `272c555e` | 薄 L1、按需 L2、父会话 Agent Loop 与交互策略的主体实现 |
| `ae6c4f5b` | 支持仅创建新路径的隔离执行 |
| `1e70d19f` | 清晰、范围受限的从零工程走直接路径，不被误判为高风险 |
| `41b512f5` | 交付展示遵从 `compact|normal|detailed`；普通模式不再把代码位置和逐项代码细节强塞给用户 |

## 免费回归

以下命令均在当前 `41b512f5` 源码后成功结束：

| 验证 | 结果 |
| --- | --- |
| `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 12m` | 通过 |
| `go test ./... -p 1 -count=1 -timeout 20m` | 通过；包括 `internal/agent`、AIP runtime、CLI 和 Windows sandbox |
| `go vet ./...` | 通过 |
| `cd desktop && go test ./... -p 1 -count=1 -timeout 20m` | 通过 |
| `cd desktop/frontend && pnpm test:all` | 通过 |
| `cd desktop/frontend && pnpm build` | 通过；bundle budget 通过 |
| `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs` | 通过；106 项 Node、5 份 PowerShell 合约、8 项 pytest 与 UTF-8 扫描通过 |
| `git diff --check` | 通过 |

构建后的隔离 CLI mock smoke 也通过：

- 命令：`aip smoke 004 --worker mock --checker mechanical --yes`
- Run ID：`20260826T112000.984Z-c725ec3b`
- 结果：`ready`，源 fixture 未修改，零 provider 调用。
- 收据：`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.1-verify-r2b-20260826\artifacts\aip-sessions\20260826T112000.984Z-c725ec3b`

## 真实普通工程 smoke

本轮在薄 L1/按需 L2 核心运行时上完成了一次新建 Python 工程的真实模型 smoke；Codex 没有为该工程编写或修改代码。

- Run ID：`20260826T103424.580Z-5a27c6e4`
- 成本：CNY `0.05978812`，4 次模型调用，1 次 Builder Attempt。
- 隔离工程：创建 `temperature_tools.py`、`test_temperature_tools.py` 和 `README.md`；Harness 真实执行 `python -m pytest -q` 并通过。
- 清晰的从零任务中，`method-graph` 因 `l2-not-activated` 被机械跳过，说明 L2 没有被默认强行调用；反思节点也按低 Assurance 跳过。
- Harness verified，A1 机械 Checker-skip 收据有效，最终状态 `ready`；源项目未被接受前保持未修改。
- 收据：`D:\AI编程项目\AIP-experiments\aip-v1-alpha.1-ordinary-smoke-20260826-r7\profile\state\sessions\aip-runs\20260826T103424.580Z-5a27c6e4`

这次真实运行发生在交付展示格式修复 `41b512f5` 之前。该后续提交只改变 L1 文本呈现，不改变任务、工具、图、权限、验证或成功判定；其行为由 `internal/aip/native` 和 `internal/aipcli` 当前回归测试覆盖。不能把这点误写成一次完整的第二次付费真实复验。

## Windows Alpha 产物

本次构建不替换正在使用的日常 AIP 安装。新构建、验收收据与回滚快照位于：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.1-20260826-r2`

| 产物 | SHA-256 |
| --- | --- |
| `AIP.exe` | `94925a3bafe2b5344d97fb19d9121de2d108f411ce26626ebb29650772d81b14` |
| `cli\aip.exe` | `f91d9576ec113ca74d582fd1ecdde6b863087f0c35d898a4f09d29a0f05e1117` |
| `AIP-v1.0.0-alpha.1-windows-amd64-portable.zip` | `8017945be92fce63c13e886049fd78b928eb1956891a68e50513a0886c72e5de` |
| `AIP-before-alpha.1-r2-active-install-rollback.zip` | `d2c69838db9edd12bfccb662782a5b38d434d7f65f76704b8f5105216a92046f` |

构建工具链：Go `1.26.5`、Wails `2.12.0`、Windows `amd64`。便携包载荷 hash 与 ZIP hash 保存在 `portable-verification.json`；当前日常安装的三个活动二进制和旧 build manifest 的回滚 hash 保存在 `rollback-manifest.json`。

新 `AIP.exe` 还在独立的 `AIP_HOME/AIP_STATE_HOME` profile 下启动 12 秒并保持存活，随后由 smoke 自己关闭：

- `desktop-smoke.json`：`alive_after_12_seconds=true`，`result=passed`
- 不影响已有桌面 AIP 进程。

## 已知边界

- 这是个人使用/比赛展示 Alpha，不承诺公众无监督可靠性。
- 当前普通工程 smoke 证明了运行时能够直接执行、验证和诚实交付；它不证明统一记忆调用 MoE 的研究假设、完整王者荣耀训练或强化学习结果。
- Docker、gamecore、网络连接和用户必须亲自启动的服务属于外部前提。它们未满足时应得到 `human-prerequisite` 交付，不应被归因成模型写代码失败。
- 小参数模型调度、强化学习实验、自动 Skill、跨任务经验注入、反馈自优化及新的认知模块明确不在第一版范围内。

## 结论

第一版第一轮已经完成：AIP 能在用户边界内让模型决定实现方式，同时把任务理解、权限、真实验证和面向人的交付保留为稳定的外层责任。后续真实 MoE 等复杂实验只用于发现可复现缺陷并形成小版本修正，不能反过来把未验证的研究效果宣传为 AIP 已有能力。
