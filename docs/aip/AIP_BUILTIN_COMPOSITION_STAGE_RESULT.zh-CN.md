# AIP 内置工具组装迁入与插件边界审计

日期：2026-09-07。起始提交：`73dc34f03`。

## 本阶段实际范围

内置工具的工作区组装责任迁入 `internal/aip/toolset`。
原 `boot.addBuiltins` 已物理删除，包括依赖进程当前目录的备用组装路径。
AIP Interaction、Execution 和未完成产品迁移的 boot 调用同一份组装实现。
保留成熟的 `builtin.Workspace`、文件/终端工具和 Sandbox 实现。

这次迁移的是组装责任，不是所有工具的行为或全部产品入口。
boot 仍拥有未迁移产品的配置、权限和生命周期，不能称其已经退出产品。

`ComposeOptions.ExecutionTools` 可以指定当前执行实例的可用内置工具：

- nil 使用原有四项默认能力，默认模型调用没有增加。
- 显式空列表不启用内置工具，不解释成全部启用。
- 输入资料的精确文件 inspector 保持原入口，不受内置工具开关替代。
- 未注册或尚未接入 AIP Authority 的工具在创建状态、调用模型之前报错。
- 选择工具不授予权限；真实调用仍使用同一个持久 Grant 和 Authority Gate。

配置选择会复制保存，不会随着调用方之后修改列表而热交换。
Workspace 在组装时绑定绝对路径；允许明确的相对目录输入，但不允许空目录
隐式继承进程 cwd。组装本身不改变进程工作目录。

这里的 ExecutionTools 是组合接口，还不是完整配置文件/UI 工具选择链。
AIP 目前仍只接入已有动作目录覆盖的能力，不能据此宣称所有旧工具和插件可用。

## 失败与修正

- 初始测试分别因工具组装包和选择构造入口不存在而失败。
- 旧配置允许在同一工具列表中填写内置工具与产品注入工具。真实 Build
  回归复现将 `ask` 当作内置工具拒绝的问题。旧调用方现在按现有注册表
  传递内置部分，保留其余配置给原注入流程，没有新增特殊名称白名单。
- 相对工作区测试复现被新组装拒绝的问题。最终在组装时解析为绝对路径，
  之后改变 cwd 仍读取原目录，保留原入口能力而避免全局目录漂移。
- 组合 Run 测试曾因测试 IDSource 始终返回同一个值而冲突；只修正测试
  ID 生成器，没有放宽生产持久记录的唯一性要求。

## 行为证据

- 工具注册错误不会留下半张目录；显式空选择不启用所有工具。
- 两份实际工具注册表先分别组装，再并发读取不同目录的同名文件，内容独立。
- Engine 使用明确选择的 `ls` 读取真实候选目录，模型请求仅包含所选内置
  工具；修改原选择切片不会将其变成写工具。
- 明确选择 write_file 后，写到 Grant 外仍被拒绝且记录能力请求，没有落盘。
- Compose 经真实 Host、候选复制、工具执行、Evidence 和 Outcome 形成 Run。
  Worker 声称全部验证完成，但没有独立验证 Finding 时，AIP 不标记 verified。
- 不支持的工具在 Compose 的 Owner 状态文件创建前被拒绝。

以上使用脚本 Provider 和真实本地工具、持久记录；未做付费模型实验，
也不是 Desktop 多标签页操作或安装版验证。

## 插件所有权映射

本阶段仅审计下列路径，未把整套插件启动流程接入 AIP。
一个函数同时承担两种责任时，下面分别标明，不把整份文件粗暴归为可删代码。

| 位置与责任 | 分类 | 迁移处理 |
| --- | --- | --- |
| boot.pluginSpecFromEntryWithOptions 的命令、参数、URL、超时、工作区字段转换 | EXECUTION_FACT | 可迁移的传输配置组装，不应附带产品授权 |
| 同函数从 config Source 推导 Authorized | LEGACY_DUPLICATE_POLICY | 后续由 AIP 当前授权产生，不能仅凭配置来源授予 Run 权限 |
| boot 的 eager/background 自动启动、LazyToolset 注册与 Controller cleanup | LEGACY_DUPLICATE_POLICY | 生命周期交给 AIP 组合边界；保留底层连接/超时能力 |
| plugin.Host.EnsureConnectedWithLifecycle 的协议握手、连接复用、超时、取消 | EXECUTION_FACT | 复用，但连接作用域必须服从 AIP 会话/Run 生命周期 |
| plugin.AuthorizeSpecLaunch、authorizeSpecLaunch 写入启动批准 | LEGACY_DUPLICATE_POLICY | 不直接迁入其产品裁决；复用身份解析，授权由 AIP 决定 |
| mcplaunch 的程序身份哈希、可变启动器版本解析 | EXECUTION_FACT | 保留可复现身份事实，不让它变成第二份用户权限解释 |
| mcplaunch.Manager.Authorize/LaunchAuthorized 的批准持久化和裁决 | LEGACY_DUPLICATE_POLICY | 与 AIP Grant 的归属必须先收束，不能双重独立批准 |
| plugin.Spec.ServerAuthorized 读取已经给定的标志 | EXECUTION_FACT | 可以消费 AIP 编译结果，不能自行扩大它 |
| plugin.remoteTool/lazyTool 的 ReadOnly、Destructive、缓存分类 | EXECUTION_FACT | 远端声明不是独立安全证明，不能由模型或服务器给自己批准 |
| boot.applyMCPIsolation 默认 host mode、自动加入用户 home 读根 | LEGACY_DUPLICATE_POLICY | 改为消费用户选择编译的范围，不能默认扩大 |
| plugin.transport_stdio 调用现有 sandbox.CommandArgs 的硬隔离执行 | HARD_ENFORCEMENT | 原样保留，不更换底座 |
| AIP Authority Governor/Gate 的读、披露、执行、联网和副作用裁决 | AIP_POLICY | 唯一产品策略来源；工具/插件只能消费 |

因此下一步不是调用现成 boot.PluginSpecs 再设置一个 Authorized=true。
必须拆开配置/身份事实、当前 Grant、启动与关闭，防止旧启动审批进入新路径。
如果不能在现有 Authority 与现有 Sandbox 内完成，应停止扩大范围并报告，
不能建立第三套权限系统或用命令/语言白名单补齐。

## 验证记录

以下检查退出码为 0：

```text
go test ./internal/aip/toolset ./internal/aip/execution ./cmd/aip -count=3
go test ./internal/aip/... ./cmd/aip -count=3
go test ./internal/boot ./internal/tool/builtin -count=1 -timeout=4m
go test ./internal/boot -count=1 -timeout=4m
go vet ./...
desktop: go test . -run '^$'
git diff --check
```

全仓全部包测试、Desktop 前端/交互、安装回归未执行。本阶段没有重跑旧 CLI
状态栏失败与 Desktop stdversion 失败；上一阶段已在干净基线复现并记录，
不能将它们视为关闭。AIP 全套中的外部环境条件跳过仍不代表能力验收通过。

## 增量与剩余

生产代码新增 113 行、删除 73 行，净增 40 行；测试和文档不计入。
新组装入口替代旧函数；没有新增任务状态机、权限状态机、Agent 或 Sandbox。
Authority 的校验复用原动作目录，不维护第二份动作权限表。

仍需完成插件配置/发现/生命周期、其余工具能力迁入、通用生产 Harness、
父会话跨进程持久化与产品控制动作，之后才能切换 CLI、ACP 和 Desktop。
本阶段没有修改版本号、安装包、快捷方式或 GitHub。
