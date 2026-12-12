# AIP

[English](README.md)

AIP 是人-AI 协作编程工具：交互层帮助用户说清想要的结果，工作层由模型自主决定如何实现。连续实现失败时，先进行独立的事实诊断，而不是继续盲目叠补丁。

## 开始使用

打开已安装的 AIP。右上角齿轮进入模型设置，可以添加或修改服务商；已有模型配置和密钥会继续使用。需要处理项目时选择工作区，添加输入文件，再描述想得到的结果。

普通聊天不创建任务。清楚的任务直接开始；只有目标不清楚或确实需要用户决定时才澄清，不要求每条消息都确认。多个对话可以同时工作；执行期间可以补充要求或暂停，暂停后可以继续当前任务，也可以取消。

自动交付会将结果应用到项目，并保留可恢复的原文件备份。明确要求先审阅时，只保留候选结果。任务状态、验证强度和交付状态分开显示，模型说“完成”不等于验证通过。

桌面版可在权限菜单选择「自定义」，分别决定写入前是否询问、是否开放本机命令、是否自动应用。已开始的任务保留原授权。暂停后，输入框留空点「继续当前任务」直接接着做；有新要求或附件时，会先处理补充内容。

想找回原件时，点「导出修改前的文件」，选择保存位置。AIP 会按原目录结构另存一份，不覆盖项目里的后续改动。对话已经翻篇时，在原消息下展开「查看这次工作」也能查到结果和备份。

日常任务默认不额外调用独立复核模型，交付明确标为“未验证”。需要时点击“独立复核成果”，复核同一个任务的已保存结果，不重新执行工作或重复应用。连续失败后的隔离诊断仍会运行。

**跨项目借鉴**：你可以直接说“记住这次出错的原因，其他项目遇到类似问题也参考”。如果一次独立复核通过且提出了可借鉴的经验，也可以在右栏展开查看后再决定是否记住。日常需求不等于长期偏好。新任务中，交互模型可从记忆索引选一条相关经验供工作模型检验，不把它当作固定做法或验收条件。你可以随时要求更正或忘记。

## 命令行

```powershell
aip
aip chat --workspace C:\work\project
aip run --workspace C:\work\project --input C:\docs\requirements.docx "完成文档要求的结果"
aip version
```

交互命令：`/stop` 暂停、`/continue` 继续、`/verify` 独立复核当前成果、`/cancel` 取消、`/confirm` 确认当前理解、`/history` 查看记录、`/apply` 应用候选、`/exit` 退出。需要授权时，会显示具体操作及编号，使用 `/approve 编号` 或 `/deny 编号` 决定。执行中发送普通文字会补充到当前工作，不会再开一套 Agent Loop。启动命令加 `--verify` 可明确要求交付前复核。

`aip serve` 提供类型化 NDJSON 接口；`aip acp` 和 `aip remote` 使用同一个 AIP 产品会话。各命令的参数可通过 `--help` 查看。

## Windows 构建与安装

准备 [go.mod](go.mod) 指定的 Go 工具链、Node.js 和 PowerShell 7。在当前源码目录执行：

```powershell
$env:CGO_ENABLED = "0"
npm ci --prefix desktop/electron
./scripts/build-aip-windows.ps1 -Version v1-local -OutputRoot ./artifacts/AIP-v1-local
./scripts/install-aip-windows.ps1 -CandidateRoot ./artifacts/AIP-v1-local
```

安装包包含 Electron 运行时，安装后不需要源码或开发服务器。已有匹配运行时可用 `-ElectronRoot` 指定。安装器同步更新桌面与 CLI 入口，保留旧程序用于回滚，不重置用户数据。

只构建命令行：`go build -o bin/aip.exe ./cmd/aip`。

## 实现来源与运行边界

AIP 负责交互、任务连续性、权限、证据、验证策略和交付。模型调用、上下文、工具、终端与插件等成熟实现主要复用自 [DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix)，桌面窗口生命周期也复用了 DeepSeek Harness 的实现。

为兼容已有用户，配置路径仍保留 `reasonix` 名称，但运行入口不再选择旧 Reasonix 产品。来源与许可证保留在 [LICENSE](LICENSE) 和 [Open Source Notices](OPEN_SOURCE_NOTICES.md)。

本次交付为 **AIP V1 可信本地使用版**，用于你自己的可信项目和文件。保留现有授权、暂停恢复、交付备份和真实验证状态；不以额外的语言、命令或固定文件路径规则限制正常工作。

本版只适合可信项目。AIP 会从工具返回文本和对话上下文中过滤当前存储的记录签名密钥原文，不会把普通文件内容或哈希当成密钥。此处理不隔离恶意脚本，也不保证识别经过变换的内容。Windows 命令默认以当前用户身份运行；网络开关控制网络工具，不是系统防火墙。专用工作进程仅在显式配置后启用，不默认创建账户或修改系统权限。

开发检查：`go test ./cmd/aip`；在 `desktop/` 下执行 `go test ./cmd/aip-desktop`。付费模型测试默认关闭。
