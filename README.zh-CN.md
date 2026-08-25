# AIP

> 人-AI协作编程工具

AIP 是一个面向个人使用和比赛展示的 AI 编程工作工具 Alpha。它在
[DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix) 的 MIT
开源代码基础上继续开发，但不是 Reasonix 的官方版本、插件或附属产品。

## 第一版解决什么

用户不必先知道文件、语言、命令或实现方案，也不应在 AI 写出大量代码后
逐行核对。AIP 第一版把责任分开：

```text
用户：说明想要的结果、边界和价值取舍
  ↓
L1 父会话：复述理解、发现真正的歧义、最后解释结果
  ↓
模型自身连续 Agent Loop：查看、编写、运行、观察、修正
  ↓
按需 L2：复杂规划、调研、失败后的方法重设计
  ↓
Harness + 独立上下文 Checker：确认环境中实际发生了什么
  ↓
L1：用人能检查的方式交付
```

执行仍是同一个模型的连续工作过程。L2 是按需出现的“方法与恢复责任”，
不是每个任务都强制启动的第二个编程 Agent。

## 面向人的交互

- L1 会用用户能理解的方式复述目标、边界和不做什么。
- 清晰且低风险的任务可直接开始；只有价值、权限或不可逆风险不清楚时，
  才每轮询问一个真正需要用户决定的问题。
- 从零创建时，交付按文件、模块和功能说明；修改已有工程时，按模块和行为
  变化说明，不要求用户逐行检查代码。
- 交付必须区分已验证、部分完成、未知和人工验收项，并说明理由、替代方案、
  风险、回滚路径，以及任何成功概率的依据。

## 自由与约束

在已授权的项目沙箱内，模型可以自行选择正常的文件、命令、测试和修正方式。
AIP 不把具体实现硬编码成固定步骤，但会机械保护：

- 冻结的用户目标、授权范围和验收标准；
- 工作区边界、禁止路径、隐藏验收隔离和危险操作；
- 最多三次写代码尝试，以及候选代码在尝试之间的连续保留；
- 对“相同候选、相同方法、相同证据”的重复尝试拒绝；
- 只有 Harness 能确认技术验证，且需要独立 Checker 和 ClaimSet 才能交付。

YOLO 只取消普通工具审批，不能绕过 AIP 的目录、沙箱、隐藏验收或危险操作
边界。Docker、gamecore 等需要用户亲自启动的条件会被记录为
`human-prerequisite` 暂停，不会被误判为代码失败，也不消耗写代码次数。

## 使用与数据隔离

新配置优先级如下：

```powershell
$env:AIP_HOME = "D:\AIP\home"
$env:AIP_STATE_HOME = "D:\AIP\state"
```

旧的 `REASONIX_HOME` 与 `REASONIX_STATE_HOME` 仅作为继承内核的兼容回退。
当新旧变量同时存在时，AIP 变量优先。

Windows 计划发布的文件名为：

```text
AIP.exe
cli\aip.exe
AIP-v1-windows-amd64-portable.zip
```

Windows 不区分 `AIP.exe` 与 `aip.exe` 的文件名大小写，因此桌面端保留在
发布包根目录，CLI 明确放在 `cli\\aip.exe`。

比赛构建不会访问上游 Reasonix 的官方更新服务，应通过 AIP 发布包更新。

## 第一版边界

第一版是个人使用与比赛 Alpha，不宣称公共环境下的无人监督可靠性。它不包含
自动生成 Skill、自动跨项目学习、模型微调、新编程语言、独立云服务或自动能力
进化。真实研究实验成功与否会被如实记录，不能替代工程验证。

## 来源与许可证

上游 MIT 许可证保留在 [LICENSE](./LICENSE)。来源和主要依赖说明见
[OPEN_SOURCE_NOTICES.md](./OPEN_SOURCE_NOTICES.md)。第一版技术验收记录见
[docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md](./docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md)。
