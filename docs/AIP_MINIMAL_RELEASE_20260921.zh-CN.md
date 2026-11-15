# AIP 极简执行交付记录

日期：2026-09-21。分支：`aip-clean-core-design`。

后续基线证据修复与新预览版见 [验证基线修复记录](AIP_INSPECTION_BASELINE_20260921.zh-CN.md)。本文件保留前一版的实际结果，不回填为后续版本成绩。

本轮交付的是极简执行预览版，不是“V1 全部完成”。沿用现有 Work、Authority、Outcome 和执行循环，没有增加 Agent、规划层、权限框架或 Sandbox。前一轮实现及局限见 [实现记录](AIP_MINIMAL_EXECUTION_20260921.zh-CN.md)。

## 本轮补齐

- 验证结果逐项处理：无效证据引用只使对应结论成为 `unavailable`，保留其他独立结论；不增加模型重试，不把无依据结论标为成功。
- Windows 构建检查编译退出码、使用原生生产标签、拒绝复用非空输出目录，并把未跟踪源码计入 dirty 标识。
- 原生桌面长日志会挤走输入框和停止按钮。回归复现停止按钮位于 y=18706；修正现有网格子项的最小高度和长文本换行后，1368、900、390 像素宽度均通过。
- 前端重启只保留 Run 查找编号，重新查询 Host 的交付与验证状态，不把本地聊天缓存当成任务状态。没有新增前端任务裁决权。
- 安装升级测试验证旧入口备份、快捷方式目标、命令行候选替换；测试清理有绝对路径校验。

## 真实模型与交付

模型使用现有配置的 `deepseek-v4-flash`，只操作合成测试项目。

两轮共八个代码任务均通过独立输出检查，候选应用后源目录与候选一致，应用不升级验证强度。同一个 Host 的查询能读回已交付状态。这不等于独立进程重启测试，也不等于八次全部验证通过。

| 轮次 | 配置修改 | 共享规则修正 | AIP 验证状态 |
| --- | ---: | ---: | --- |
| 首轮交付复测 | 2 | 2 | 2 次部分验证，2 次未验证 |
| 逐项证据处理后复测 | 2 | 2 | 2 次部分验证，2 次未验证 |

后一次未验证原因：一例检查器 JSON 被截断（`unexpected EOF`）；另一例所有检查都缺少可接受的独立证据。逐项处理修复的是证据丢失问题，**没有证明它提高了这组场景的完全验证率**。保留候选交付能力，不伪造成功、不继续重试直到数字好看。

前一轮十二个普通聊天、想法讨论、Word、文本 PDF、配置修改与结构修正场景见实现记录。上述八次是追加交付测试，不重复算作那十二次。

机器可读汇总：[八次交付结果](evidence/minimal-execution-delivery-20260921.json)。原始事件和收据保存在本地 `artifacts/experiments/minimal-execution/20260921-release-delivery*`，不上传配置、API Key 或用户项目。

八次合计 122 次调用，本地价格配置估算 USD 0.0355287128，不是供应商账单。

## 原生桌面

通过真实 Windows 文件选择器建立隔离测试工作区，发送修改 `first.json` 的任务，切换至另一个会话再返回，点击“应用交付”。实测 `first.json.enabled=true`，另一个文件保持不变；事件记录了 `delivery_delivered`。该次 AIP 验证为 `unverified`，界面没有将应用结果冒充验证通过。

并发、跨会话回调隔离、首次停止、草稿与附件绑定有前端和后端确定性回归；本次原生操作不宣称覆盖两个长任务同时运行。

最终发布二进制另行运行 `second.json` 修改场景，源项目在点击“应用交付”前保持不变；应用后 `second.json.enabled=true`，`first.json` SHA256 不变。关闭进程后重新启动，界面从 Host 恢复同一 Run 的 `blocked / unverified / delivered`，未错误升级验证结果。另一个会话的普通问答直接得到回答。原生测试使用与安装包哈希相同的二进制及隔离 `AIP_HOME`，没有操作用户实际项目。

该次原生任务也暴露了未解决的问题：独立检查器只看到修改后文件，没有拿到可比较的基线，随后把“无法证明没有其他改动”标为 `failed`。独立文件对比确认候选内容符合要求，因此不能把这个停止归为实现失败或环境问题；它同时涉及 AIP 的证据供应缺口和模型将证据不足误判为反证。此次仅记录，不用固定文件名规则或自动放行来掩盖。Run 为 `run-e4a6cf53aa3d42f76d401db9824def37`。该场景不计入上面的八次统计。

旧会话若从未保存 Run 查找编号，本次没有实现其自动迁移；不能把新增会话的重启通过当成旧版全部历史迁移通过。

## 回归边界

- `go test ./internal/agent ./internal/aip/... ./cmd/aip -count=1 -timeout=5m` 通过。
- Desktop Go 测试及两侧相关 `go vet` 通过。
- 前端 12 项会话测试和真实浏览器布局回归通过；浏览器测试依赖 Playwright，可用 `AIP_TEST_BROWSER_CHANNEL=msedge` 复用已安装 Edge。新增回归同时验证：迟到的查询不能覆盖刚完成的交付，旧 Run 不能盖掉新的理解确认。
- 构建失败、未跟踪源码身份和 Windows 升级测试通过。
- `git diff --check` 通过。
- `go test ./cmd/... ./internal/...` 全量扫描并非全绿：`internal/installsource`、`internal/remote/workbench/files`、`internal/repair` 的符号链接用例受本机权限限制；`internal/remote` 的 OpenSSH include 用例返回 255。没有为了测试开启系统权限或改安全设置。
- 工作区旧 `artifacts/experiments/v1-recheck` 中另有失效 Go 探针；不删除用户实验来制造全绿。

## 仍未完成

独立检查器的结构化输出和证据引用仍不够稳定；主界面的部分状态与交付摘要仍是英文；创建模式、个性化反馈、长时间研究任务不在本轮交付内。重复修补诊断仍依赖可观察工具边界和相同失败指纹，不能证明任意脚本内部多次修改都能被识别。

正式 V1 全面完成的声明仍然不成立。本预览版用于实际使用和继续暴露问题。

## 安装与源码身份

- 安装版本：`v1.0.1-preview.20260921`。
- 二进制源码提交：`2a7b92911c10a4c0bd7acfb4326ba9acc6e80345`，从该提交的干净克隆构建，无 `+dirty`。
- GitHub：`https://github.com/3371879035-lang/AIP/tree/aip-clean-core-design`。源码已推送并通过远程引用核对；本记录的后续文档提交不改变二进制源码身份。未合并 `main`，未发布 GitHub Release 二进制附件。
- 构建包：`artifacts/AIP-v1.0.1-preview.20260921-windows-amd64`。
- 桌面 SHA256：`98e07602a2652c986a689f6c34cd8a1209654608b731a28b266dde01ce9a8d3c`。
- CLI SHA256：`7322c663eed3bc6f353265e532af67c8c6cac10312c32ae18600aaa6a31624a5`。
- 安装目录：`C:\Users\huani\AppData\Local\Programs\AIP`；桌面 `AIP.lnk` 指向该目录的 `AIP.exe`。
- 新 PowerShell 使用机器与用户 PATH 后，`aip` 解析到安装目录的 `bin\aip.exe`，`aip version` 返回上述版本和完整提交号。安装文件与构建包哈希一致。
- 旧入口和快捷方式备份：`C:\Users\huani\AppData\Local\Programs\AIP\backups\20260921-082545063`，旧版本目录仍保留。
