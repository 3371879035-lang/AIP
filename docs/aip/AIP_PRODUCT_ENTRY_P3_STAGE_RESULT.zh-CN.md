# AIP Product Entry P3 阶段结果

## 结论

P3 已建立新的本地产品热路径：

```text
AIP CLI / AIP Desktop
        ↓
internal/aip/product.Session
        ↓
AIP TurnHost
        ↓
AIP owners + reused execution capabilities
```

新的 Windows 候选构建不再打包 `cmd/reasonix` 或旧 `desktop.App`。旧源码仍
保留为来源、兼容实现与历史测试，但不再是 AIP 的生产入口。

## 接管与退出

- CLI 默认配置由工作区的只读配置快照进入 AIP composition root；不要求必须
  存在一份实体配置文件。
- 新 Desktop 位于 `desktop/cmd/aip-desktop`，只依赖 AIP product session，
  不依赖 `boot`、`control`、`recovery` 或旧 Desktop 根包。
- Desktop shell 只保存会话身份、工作区、模型选择、Authority 选择和事件游标；
  Run、Attempt、Verification 与 Delivery 仍由 AIP Host 持久化和裁决。
- 每个桌面任务拥有独立 session 与 action lock；不同任务可以并行，同一任务的
  顶层动作保持顺序。
- 用户附件以结构化 `InputSpec` 进入 AIP，不经过隐藏 evidence path 白名单。
- Windows 生产布局将桌面放在 `AIP.exe`，CLI 放在 `bin/aip.exe`，避免大小写
  不敏感文件系统上的相互覆盖。

## 用户可见语义

- Run、验证和交付显示为三个独立轴。
- 默认界面只显示普通语言摘要与下一步；事件、收据和低层代码进入“技术详情”。
- 权限控件只产生 `protected | auto | full-access` 的 AIP Authority 选择。
- 读、本地披露、联网和写入能力仍由现有 Authority 与 Sandbox 强制执行，未新增
  第三套权限框架。

## 生产代码变化

- 新增一套干净的 AIP Desktop shell 与静态前端；它替代旧 Desktop 产品入口，
  不是包住旧 Controller 的 adapter。
- CLI 配置入口由“查找单个配置路径”改为“读取有效配置快照”。
- 反套壳测试从扫描退出热路径的历史源码，改为检查实际生产入口依赖图与构建清单。
- 默认模型调用次数不变；普通 chat 仍为一次 interaction 调用，Run 仍按 AIP Host
  的既有策略使用执行与验证调用。

## 验证证据

- `go test ./internal/aip/... -count=1`：通过。
- `go test ./cmd/aip -count=1`：通过。
- `cd desktop; go test ./cmd/aip-desktop -count=1`：通过。
- `node --check desktop/cmd/aip-desktop/frontend/dist/app.js`：通过。
- `scripts/build-aip-windows.ps1 -Version p3-smoke`：生成独立 Desktop/CLI，
  manifest 同时包含两个不同文件和 SHA-256。
- `bin/aip.exe version`：输出嵌入版本与源码 revision。
- `git diff --check`：通过。

## 尚未包含

P3 不代表整个计划完成。ACP、远程 transport、安装替换、真实模型矩阵和最终发行
仍属于 P4/P5；在这些门槛完成前不安装、不推送、不声明最终融合完成。
