# AIP / Reasonix 所有权契约

状态：V1 所有权翻转的强制架构约束
日期：2026-08-31
基线分支：`aip-v1-native-integration`
基线 HEAD：`5590d917f9e503224fc54f285dc74d121fd2a148`
既有暂存补丁：`11994678f9dbe16f2e024e5b12c29dcc4d9aae9a`

## 目的

本契约只规定产品与运行时所有权，不新增功能，也不规定具体实现技术。

AIP 是唯一的产品控制面。Reasonix 是可复用的执行底座。Sandbox 是硬隔离执行机制。Harness 与 Checker 产生独立验证事实。

“唯一权威”不表示建立一个巨型 Manager，而表示每一类决定只有一个权威来源。组件可以保存履行职责所需的内部状态，但不能借此取得其他组件的裁决权。

## 所有权

### AIP 拥有

- 用户交互及用户可见语义；
- 是否建立持续 Run；
- Run、Attempt 与 Checkpoint 的治理和连续性；
- Authority 与风险裁决；
- Block、Resume、Cancel 与终止语义；
- Evidence 的登记、来源关系、生命周期与展示；
- Acceptance policy；
- Delivery 及其面向用户的含义；
- 失败后继续、换策略、请求用户、重新验证或停止的治理决定。

### Reasonix 拥有

- 模型调用；
- Context 机械能力；
- Tool 与 Terminal 的具体执行；
- Plugin；
- 低层 Agent Loop；
- 执行期临时状态；
- 执行事实和候选行动建议。

Reasonix 可以报告事实并提出行动，但不得：

- 授予或扩大 Authority；
- 裁决 AIP Run 的终态；
- 把一次 Turn 或 Attempt 失败等同于 Run 失败；
- 声明 AIP 完成；
- 决定是否交付；
- 定义用户可见的任务状态和结果含义；
- 要求通过新聊天或新任务恢复本可在原 Run 中继续的工作。

### Harness 与 Checker 拥有

- 独立验证发现；
- 机械证据的通过、失败、未知和适用范围；
- 对候选与验收条件之间关系的独立判断。

AIP 可以登记和解释这些发现，但不得改写其事实结果。Worker 的 `done` 不能覆盖 Harness 或 Checker 的失败、未知或缺失证据。

### Sandbox 拥有

- 文件系统、进程树与网络边界的硬执行；
- 对操作系统无法安全执行之行为返回 enforcement failure；
- 路径逃逸、符号链接逃逸、进程隔离和网络隔离等底层约束。

Sandbox 不拥有产品权限语义，不向用户解释 Authority，也不裁决 Run、Acceptance 或 Delivery。

## Run 升级条件

Run 不以“是否修改文件”为判断标准。

当工作需要跨步骤持续执行、持久状态、失败恢复、风险治理或可验证交付时，AIP 建立 Run。简单问答与即时说明保留为普通 AIP 对话，不承担 Contract、Harness 或 Checker 税负。复杂只读审计可以建立 Run。

## 独立状态轴

以下状态不得重新压缩为单一 `Ready/Failed`：

```text
Run:
running / blocked / failed / cancelled / completed

Delivery:
none / candidate / delivered

Verification:
verified / partially_verified / unverified
```

完成声明强度不得超过证据强度。缺少完整验证不阻止候选或部分验证结果的诚实交付，但不得显示为完全验证完成。

## 唯一权限策略

`保护 / 自动 / 完全访问 / 自定义`只能编译成同一份 AIP Authority。Reasonix、Shell、Plugin、Worker 与 Sandbox 只消费编译后的有效权限，不得创建第二份用户权限解释。

至少区分以下能力：

```text
READ_LOCAL
DISCLOSE_TO_MODEL
SEND_TO_NETWORK
USE_CREDENTIAL
WRITE_OR_DELETE
EXTERNAL_EFFECT
```

用户明确提供的输入在授权范围内必须可访问。格式损坏、解析不支持或安全解析失败可以作为能力失败报告，但不得伪装成路径未授权。

模型、网页、附件和项目内容都不能替用户扩大 Authority。执行模型可以请求能力，不得批准自己的请求。

## 风险事实与裁决

Host 与 Sandbox 机械产生风险事实，包括：

- 影响路径和对象数量；
- 是否受版本控制或存在可恢复副本；
- 可逆性、持久性与影响范围；
- 网络目的地和离开本机的数据；
- 凭据使用；
- 资源或金钱消耗；
- 外部系统副作用。

执行模型最多把已产生的事实翻译成普通语言。风险事实和是否需要用户确认的裁决均不得由执行模型自行决定。

## 失败与连续性

- Attempt failed、Run blocked、Run failed、Run cancelled 和 Run completed 是不同事实；
- 缺环境、缺权限或单次执行失败默认产生 Blocker 或下一 Attempt，不自动结束 Run；
- Blocker 清除后继续同一个 Run；
- Checkpoint 恢复必须恢复 AIP 工作状态、Authority 快照和 Evidence 关系，不能只回滚聊天消息；
- 连续两次同类实现失败后，第三次写入前必须基于隔离事实重新诊断失败类型；
- 用户纠正任务理解后，旧解释不得继续被冻结或执行。

## 用户展示

AIP 是唯一默认展示层。普通用户默认只看到：当前状态、发生原因、需要决定的事项、可交付结果和剩余限制。

`Host`、`Harness`、`Checker`、`Candidate`、`method-work-failed`、原始 stderr 和内部收据只进入可展开的技术详情或审计记录。内部状态不得直接序列化为聊天回答。

## 复用与禁止事项

本阶段保留现有 Reasonix 模型、Context、Tool、Terminal、Plugin、Agent Loop、Seatbelt、bubblewrap 与 Windows Sandbox。

禁止：

- 新增或替换 Sandbox；
- 新增第三套权限系统；
- 按语言、Python 版本、命令形式或固定 evidence path 建立通用限制；
- 为单一测试新增特殊命令白名单；
- 用 UI 改名代替所有权翻转；
- 大面积重写成熟 Reasonix 执行能力；
- 在未完成映射前删除疑似重复策略。

若实现需要触发任一禁止事项，必须停止修改并报告原因。

## 完成判据

只有反套壳 E2E 全部通过，并且 Reasonix 不再能够独立裁决 Authority、Run termination、Completion、Delivery 和用户语义，才可声明 AIP / Reasonix 所有权融合完成。
