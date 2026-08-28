# AIP

> 人-AI协作编程工具

这是 AIP 的个人 Alpha 便携发行包。AIP 帮助用户用自然语言描述软件目标、边界和验收方式；模型在已授权的项目范围内完成工作，Harness 和独立检查只依据真实产物与运行证据判定技术结果。

## 快速开始

1. 运行安装脚本：

```powershell
Set-ExecutionPolicy -Scope Process Bypass
.\install-aip-command.ps1
aip help
```

安装会把桌面程序放到 `%LOCALAPPDATA%\Programs\AIP`，创建桌面与开始菜单快捷方式，并把 CLI 放到 `%LOCALAPPDATA%\AIP\bin`。`aip` 命令会立即可用，同时保留用户级 PATH 作为长期入口。安装不会修改 `reasonix` 命令或其数据。

也可以不安装，直接双击便携包中的 `AIP.exe`。需要移除 AIP 安装内容时运行 `uninstall-aip-command.ps1`；该脚本只删除 AIP 自己创建的程序、快捷方式和 PATH 项。

## 使用边界

- AIP 会在需要时复述它对任务、边界和验收的理解；这帮助用户发现模型理解偏差，不表示模型的理解天然正确。
- 清晰、低风险的小任务可直接执行；存在价值、权限、不可逆风险或关键验收歧义时，AIP 一次只询问一个问题。
- AIP 不要求用户逐行检查代码。新项目交付按文件、模块和功能说明；已有项目交付按模块和可观察行为变化说明，并附真实验证证据、风险和回滚方式。
- YOLO 仅跳过普通工具确认，不能绕过 AIP 的项目边界、禁止路径、危险操作和验证门。

## 数据与更新

此版本优先使用独立的 `AIP_HOME` 与 `AIP_STATE_HOME`。它不会迁移、删除或覆盖原 Reasonix 数据。

比赛发行包不连接上游更新服务。请使用新的 AIP 发行包进行更新。

## 来源与许可

AIP 基于 MIT 许可的 [DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix) 源代码进行独立修改和发行，不是上游官方版本，也不代表上游立场。完整说明见 [OPEN_SOURCE_NOTICES.md](./OPEN_SOURCE_NOTICES.md) 与 [LICENSE](./LICENSE)。
