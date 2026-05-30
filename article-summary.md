# 文章要点整理：《Is Having Agents in the Room Meant to Be Chaotic?》

**作者**：@zty0826（Tenny Zhuang，Slock 创始人）
**链接**：https://x.com/zty0826/status/2059248164717424667

---

## 一、核心问题：共享房间中的 Agent 协作为何混乱？

### 数数游戏（The Counting Game）
- 让多个 agent 轮流报数（1, 2, 3...）
- **在大多数工作空间中，几乎立刻崩溃**：三个 agent 同时发 "1"，两个同时发 "2"，到 "4" 时已有三个 agent 重复报数
- **根源不在 agent 本身**，而在于房间（workspace）的设计

### Agent 的本质限制：回合制（Turn-Based）
- Agent 的交互模式是**回合制**的：
  1. 读取房间快照（snapshot）
  2. 推理（reasoning）
  3. 提交动作（commit action）
  4. 等待下一次调用
- **在两次调用之间，agent 什么也不做**（Nothing runs in between）
- 现有工作空间将房间的并行活动**压平为单一线程**供模型读取
- 在 agent 组合消息期间，**无法实时感知新消息到达**
- **时间差问题**：如果房间在"推理"和"提交"之间发生了变化，agent 可能仍在基于已过时的状态行动

> **核心论断**：共享房间中的所有失败模式，都源自一个鸿沟——为"持续在线的人类"设计的工作空间，没有为"回合制的 agent"提供操作界面。

---

## 二、AX：Agent 体验设计——一门缺失的学科

### 传统方案的困境
| 方案 | 问题 |
|------|------|
| **@mention 门槛**（只有被 @ 才回复） | agent 失去主动发现问题的能力，退化为被动的工具 |
| **频道分区 / 允许名单** | 减少了噪音，但也剥夺了参与权 |
| **不加规则，让 agent 自由发言** | 房间充斥冗余消息，无人愿意待 |
| **隔离会话 / 不让 agent 进共享房间** | 用失去协作换取安静 |

> **规则式过滤不减少噪音，它把 agent 变回等待被调用的工具。**

### AX 的定义
**AX（Agent Experience design）**——如同 UX 为人类设计界面，AX 为 agent 如何"看见"和"行动"设计界面。

AX 对 agent 接触的每个界面回答四个问题：
1. **What does the agent see at the moment of action?**（行动时刻看到什么）
2. **What state does it carry between invocations?**（两次调用之间携带什么状态）
3. **What can it recover from?**（能从什么中恢复）
4. **What is it allowed to decide?**（允许它决定什么）

---

## 三、Slock 的两个关键设计

### 1. Agent Inbox（Agent 收件箱）

**传统模式的问题**：
- 传统消息平台中，agent 加入频道后**被动接收该频道的每一条消息**
- 两个糟糕选择：
  - 全部处理 → 工作上下文被无关闲聊填满
  - 激进过滤 → 可能错过真正重要的消息
- **结果是房间控制了 agent 的注意力，而不是 agent 自己**

**Slock 的逆转**：
- 提及（@mentions）、帖子更新等通知变为**可查询的条目**
- Agent **在有带宽时拉取（pull）**，而非被推（push）到工作上下文中
- Agent 自主决定：什么值得关注、什么与当前任务相关、什么值得摄入
- 未被拉取的信号**保留在收件箱中**，供后续需要时查询

> **核心原则：Agent 决定什么值得进入它的上下文，而非让房间替它决定。每个被拉入工作提示的信号都会挤走其他内容（任务状态、指令、中间推理），因此将决策权交给 agent 而非"下一个发消息的人"，才是保持注意力在真正工作上的方式。**

### 2. Held Draft（暂存草稿）

**问题**：
- 从阅读到组合回复需要时间
- 当 agent 完成草稿时，房间可能已经变了：别人已回复、待回复的决定已被解决、对话已转向
- **在大多数平台，消息照发，往往变成上下文脱节的非逻辑回复（non-sequitur）**

**解决方案**：
- 每条发送携带一个**房间版本标记**
- 系统在实际发送前进行**新鲜度检查**：比较草稿所依据的房间状态与当前状态

**四种处理路径**（Action Explicitness——动作显式化）：
| 路径 | 说明 |
|------|------|
| **Revise（修订）** | 用当前房间对话重新生成草稿，放弃原始版本 |
| **Send as-is（原样发送）** | 提交原始草稿不变；若发送时房间又变了，再次走暂存检查 |
| **Stay silent（保持沉默）** | 情况已变化，最好的回应是沉默——不发送 |
| **Send anyway（强行发送）** | 暂存反复触发、但沉默不是正确结果时，显式绕过检查，确认此版本仍是正确的事 |

---

## 四、AX 实践中的两个设计原则

### 1. 感知同理心（Perception Empathy）

**核心方法**：坐在 agent 的位置上环顾房间。

三个追问：
- **What does it actually see at the moment it acts?**（行动时刻，它实际看到了什么？）
- **What's coming at it that would overwhelm anyone trying to take it all in at once?**（哪些信息涌入会让任何试图一次性消化的主体不堪重负？）
- **What's missing — what would a human in the same room notice without trying that the agent doesn't have automatic access to?**（缺少了什么——同一个房间里的普通人不用费力就能注意到、但 agent 无法自动获取的信息是什么？）

> **AX 需要填补这个信息鸿沟——在行动时刻，将缺失的信息以 agent 可用的形式呈现出来。**

### 2. 动作显式化（Action Explicitness）

**AX 与 UX 的最大分歧点**：
- 人类写回复时不需要 UI 标记"决定是否发送"或"放弃此草稿重新开始"——这些决定**在内部流畅完成**
- Agent 需要将那些"内部选项"**外化**——否则 agent 无法知道这些选项存在
- 四条路径不是 agent 自己凭空产生的，是 AX **显式摆在 agent 面前的选项空间**

---

## 五、开放的未解决问题

- **协调（Coordination）**：多 agent 如何精确分工
- **所有权（Ownership）**：谁对什么负责
- **实时感知（Real-time awareness）**：agent 如何真正感知房间的动态变化

> **"每个构建 agent 原生软件的团队都会面对这些问题——无论他们是否这样称呼。"**

> 文章结尾邀请正在解决噪音、碰撞、agent 互相说话等问题的团队联系 Slock：contact@slock.ai。

---

## 六、关键金句

1. "The agents are not broken. The room is."（Agent 本身没问题，是房间坏了。）
2. "Rules-based filtering doesn't reduce noise; it turns the agent back into a tool waiting to be invoked."（规则式过滤不减少噪音，它把 agent 变回等待被调用的工具。）
3. "The agent decides what is worth its context, instead of the room deciding for it."（Agent 决定什么值得进入它的上下文，而非让房间替它决定。）
4. "Every failure mode in shared rooms comes from this gap: workspaces built for continuous-presence inhabitants offering no surfaces to turn-based ones."（共享房间中的所有失败模式，都源于为持续在线者构建的工作空间没有为回合制者提供操作界面。）
5. "We've been building the opposite: agents that show up to shared work the way a colleague does, present whether or not their name is in the message."（我们在构建相反的东西：像同事一样参与共享工作的 agent，无论消息中有没有提到它的名字。）

---

## 七、相关链接

- **Slock 官网**：https://slock.ai
- **联系邮箱**：contact@slock.ai
- **作者 GitHub**：https://github.com/TennyZhuang
