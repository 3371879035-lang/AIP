# AIP 输入材料化阶段结果

日期：2026-09-04  
核心提交：`de8dbf589`  
分支：`aip-clean-core-design`

## 结论

本阶段把“已登记任务输入如何成为模型可消费材料”的生产责任迁入
`internal/aip/artifact`。AIP Execution Engine 现在直接组合一个通用的
`inspect_artifact` 只读能力；它只能选择 Task Contract 中的精确文件，
仍由同一份 AIP Authority 决定本地读取和向模型披露。

这不是 Desktop 附件故障的局部放行规则。Host、Run、Acceptance、
Delivery 中没有新增 Word、PDF、图片、Python、命令或路径关键词。

## 所有权变化

新 Owner：

- `internal/aip/artifact`：输入身份复核、格式识别、有界本地材料化。
- `internal/aip/execution`：把材料能力与低层 Agent Loop 组合。
- `internal/aip/authority`：继续独占 `READ_LOCAL` 与
  `DISCLOSE_TO_MODEL` 裁决。

退出的旧责任：

- `internal/control/refs.go` 不再拥有 PDF 可执行程序发现、超时、进程树
  终止、输出限制、Python 库回退和提取脚本。
- 旧 Control 引用流程仅委托 AIP 的 PDF 提取实现，保留旧界面兼容显示。
- Execution 事实投影删除了“工具名不是 `read_file` 就视为文件写入”的
  特判，改为消费 Tool 协议原有的 `ReadOnly` 事实。

生产 Owner 数量：每类仍为 1；未新增权限对象、Run 状态机或完整旧
Runtime Adapter。

## 已证明行为

- 外部 DOCX 作为精确 Task Contract 输入，可在没有 Shell 权限的情况下
  由标准库 ZIP/XML 解析，并在同一 AIP Run 内用于后续执行。
- DOCX Run 的候选修改通过独立 Harness，最终状态为 `completed + verified`。
- PDF 文本提取有 8 秒超时、64 KiB 文本/错误输出上限，并继续复用本机
  `pdftotext` 或已安装 Python PDF 库；未安装能力只形成诚实工具结果。
- 图片字节通过已有 `tool.ImageTool` 和 `provider.Message.Images` 结构化通道
  传递，不把 base64 塞进文本；纯文本模型是否能理解图片仍取决于模型。
- 同目录未登记的兄弟文件仍被 Authority 拒绝。
- 输入文件在登记后变化会在材料化前因 SHA-256 不一致被拒绝。
- 任意只读工具不会再被事实层误报为文件修改。

## 明确保留的限制

- 没有 OCR。扫描版或纯图片 PDF 仍需要以后迁入 OCR/视觉能力。
- 没有云端文档转换，也不会自动上传文件。
- DOCX 当前提取正文、页眉、页脚、脚注、尾注和批注中的文字；复杂版式、
  嵌入对象和图中文字不在本阶段承诺内。
- 图像理解取决于所选模型是否支持视觉；AIP 不会伪造识图结果。
- 尚未把 Desktop/CLI/ACP 的附件提交入口接到 Clean Core TurnHost。
- 尚未实现 Parallel Run scheduler，因此这不是可安装的下一版 AIP。

## 代码增量

按核心提交 `de8dbf589` 的 `numstat` 分类：

- 生产代码：新增 598 行，删除 150 行，净增 448 行。
- 测试代码：新增 385 行，删除 33 行，净增 352 行。
- 默认模型调用：`+0`。只有模型实际调用 `inspect_artifact` 时增加一次普通
  工具往返，不增加独立 Agent 或预处理模型调用。
- 新依赖：`0`。

## 验证

通过：

```text
go test ./internal/aip/artifact ./internal/aip/authority ./internal/aip/execution ./internal/aip/e2e -count=1
go test ./internal/control -count=1
go test ./internal/aip/... -count=3
go vet ./internal/aip/...
go vet ./...
git diff --check
```

全仓 `go test ./... -count=1` 未全绿，但所有 AIP、Agent 和 Control 包通过。
失败分类如下：

- 稳定既有失败：`internal/cli/TestModelSwitchRefreshesCustomStatusline`。
- 当前 Windows 无符号链接权限：`internal/installsource`、
  `internal/remote/workbench/files`、`internal/repair` 的相关测试。
- OpenSSH 环境：`internal/remote/TestSSHConfigAliasesIncludeImportedFiles`。
- 全仓并发负载中偶发：`internal/provider/openai` 重连测试和
  `internal/serve` 并发恢复测试；两项单独复跑均通过。

上述失败没有位于本次改动依赖路径，未用 AIP 补丁掩盖。

## 尚未完成

本阶段只关闭迁移账本中的“输入材料化”子项。V1 Clean Core 仍至少需要：

1. 将 Desktop、CLI、ACP 的用户输入和附件真正接入 AIP TurnHost。
2. 迁入 Terminal、Git、MCP/plugin 等执行能力并移除旧产品裁决路径。
3. 实现独立 Run 并行调度与同工作区写冲突治理。
4. 完成可安装产品的 AIP Presentation 和旧产品热路径退出。
