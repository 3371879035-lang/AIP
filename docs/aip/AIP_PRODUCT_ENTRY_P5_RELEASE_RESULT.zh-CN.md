# AIP Product Entry P5 发布结果

## 结论

P1-P5 已完成 AIP 产品入口与运行所有权收束。Windows 候选只发布新的
`cmd/aip` 与 `desktop/cmd/aip-desktop`；两者直接组合 AIP Product Session 和
TurnHost，不通过旧 `boot.Build`、`control.Controller`、旧 Desktop App 或旧
Reasonix 会话生命周期。

Reasonix 来源代码仍诚实保留在源码、许可证与开源声明中，作为模型、工具、终端、
插件、SSH 和沙箱等成熟实现的来源；它不再作为 AIP 候选中的完整产品运行时。

## 最终生产热路径

```text
Desktop / CLI / ACP / Remote / NDJSON
                -> AIP Product Session
                -> AIP TurnHost
                -> Work / Authority / Outcome owners
                -> AIP Execution Engine
                -> model + context + tools + terminal + plugins + sandbox
                -> Evidence / Acceptance / Delivery / Presentation
```

生产依赖扫描确认，发布入口中不存在 `boot.Build`、`control.Controller`、
`control.SessionAPI`、`RunTurn` 或 `SubmitDisplay`。旧源码仍可供来源审计和兼容
测试，但不进入 AIP 安装包。

## 本阶段关闭的问题

- PDF 文本层由 AIP 本地原生读取能力处理，不再依赖 Python、`pdftotext` 或模型
  多模态能力；外部工具只作为兼容回退。
- 默认 Execution Engine 迁入成熟的 `ls` 目录发现能力。模型可以先看到项目事实，
  不再猜文件名或因只读 Shell 被拒而停下。
- OpenAI-compatible 模型可以在普通工具调用旁附带进度文字；AIP 的结构化终态工具
  仍禁止混入可见文字，避免 Worker 文本覆盖产品裁决。
- 1024 与窄窗口不再用浮层覆盖工作区；窄窗口保留新任务、任务切换、输入和
  Run/验证/交付三轴。

这些改动没有新增语言版本规则、命令白名单、Sandbox、权限框架、Agent、图节点或
第二份任务状态。

## 行为验证

反套壳与黑盒场景覆盖：

- 用户显式 Word/PDF 输入可读，附件不经过隐藏 evidence path 白名单；
- 两个独立会话和 Run 可并行，同工作区 Delivery apply 由既有 lease 串行化；
- Attempt 失败不等于 Run 失败，缺环境可 blocked 后在同一 Run 继续；
- 连续失败在第三次写入前进入事实隔离诊断；
- 理解纠正后旧解释不能冻结或执行；
- Worker 自报完成不能覆盖 Harness/Checker，Worker 请求权限不能自行扩大 Authority；
- Run、Verification、Delivery 独立持久化并通过 AIP Presentation 投影；
- ACP、Remote 与本地入口使用同一 Product Session 语义。

聚焦测试、AIP E2E、CLI、ACP、Remote、安装升级测试、PowerShell 解析、JavaScript
语法、UTF-8、`git diff --check` 均通过。`go vet ./...` 通过。新 Desktop
`go test ./cmd/aip-desktop` 与 `go vet ./cmd/aip-desktop` 通过。旧 React 前端的
lint、TypeScript、Vite build 与 bundle budgets 通过；新 Desktop 另完成
1440x900、1024x768、390x844 三档 Playwright 像素检查。

## 全仓收据

根模块 126 个包逐包运行，122 个通过，4 个失败。完整收据：

`artifacts/verification/p5-full-20260920-193909/root-packages.jsonl`

SHA-256：
`89427E31F8C4A9182A5D62151F4187E662883B9FECDA061406378B531D45DB4F`

4 个失败均位于未发布的旧兼容能力，并由本机环境直接触发：

- `internal/installsource`：Windows 当前进程没有创建符号链接的权限；
- `internal/remote`：本机没有可用 OpenSSH `ssh -G`；
- `internal/remote/workbench/files`：符号链接测试缺少权限；
- `internal/repair`：符号链接恢复测试缺少权限。

Desktop 模块 6 个包中 5 个通过。唯一失败是未发布的旧 Desktop 根包在五分钟内
跑到历史快速项目切换 Shell 测试后超时；新的 `cmd/aip-desktop` 已独立通过测试与
vet。该失败不归因为 AIP，也不通过修改新 AIP 代码掩盖。

## 真实模型证据

多场景准入、附件、并行、阻塞恢复、失败诊断和虚假完成由确定性黑盒矩阵覆盖；
在此基础上，使用当前配置的 `deepseek-v4-flash` 对完整执行切片连续运行同一受控
任务 3 次，3 次均为：

```text
Run = completed
Verification = verified
Delivery = candidate
Attribution = none
```

总计 17 次模型调用、33,473 tokens、估算费用 USD 0.0019552288。单次调用数为
5、6、6。迁入目录发现能力前的同一场景需要 18 次调用、130,945 tokens；因此
本轮不是增加提示词或重试，而是补齐通用执行事实后减少盲猜。

原始去凭据收据位于 `artifacts/verification/p5-real-model-after-ls*.json`。这里把
“多场景行为正确性”和“真实模型稳定性”分开统计，不把一次模型表现外推成所有
自然语言任务都已验证。

## 已知边界

- Remote 已通过 SSH transport、host key、ACP frame 和状态语义测试；当前主机没有
  可用的真实 SSH 目标，因此不宣称完成外部主机现场联调。
- Playwright 使用静态 HTTP 预览检查布局，Wails IPC 脚本在该预览中预期 404；
  这不属于打包后的 Wails Desktop 行为。
- 没有为解决这些环境项放宽 Sandbox 或增加特例。

最终候选必须从本报告所在的最终提交构建。候选 manifest、二进制 SHA-256、安装
投影和 GitHub remote revision 保存为发布后的机器收据，不反向改写源码提交，避免
候选 revision 与源码 revision 形成循环不一致。
