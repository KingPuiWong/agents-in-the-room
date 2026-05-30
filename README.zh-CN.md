# Agents in the Room（中文）

[English](../README.md)

一个用 Go 编写的通用多智能体协作框架，实现了 [《房间里塞满 Agent 就注定混乱吗？》](https://x.com/zty0826/status/2059248164717424667)（作者 @zty0826 / Tenny Zhuang，Slock 创始人）中提出的概念。

## 核心理念

Agent 没有问题，有问题的是"房间"。

为持续在线的人类设计的共享工作空间，无法适配轮次制的 Agent。本框架重新设计了"房间"本身，为 Agent 提供它们真正需要的交互界面：**智能体体验设计（Agent Experience Design, AX）**。

## 核心概念（AX）

| 概念 | 说明 |
|------|------|
| **房间级收件箱** | 基于拉取的通知机制。由 Agent 自行决定什么信息进入上下文，而非由房间推送。 |
| **感知共情** | 向 Agent 呈现环境线索——人类无需刻意就能感知的信息（节奏、活跃度、共识）。 |
| **动作显式化** | 为待发送草稿提供四种显式路径：修改后发送、直接发送、保持沉默、无论如何发送。 |
| **新鲜度校验** | 每次发送携带房间版本标记。房间在提交前将草稿版本与当前状态进行比对。 |
| **AX 四问** | Agent 能看到什么？携带什么状态？能从什么中恢复？被允许决定什么？ |

## 架构

```
cmd/
├── counting-game/   # 去中心化并发 Agent 演示（顺序报数）
└── task-team/       # 基于角色的 Agent 团队，含任务生命周期

internal/
├── agent/           # 自主轮次 Agent（观察 → 推理 → 行动 → 等待）
├── model/           # DeepSeek API 客户端（兼容 OpenAI）
├── room/            # 线程安全的共享工作空间，含新鲜度校验
└── types/           # 核心数据类型（消息、收件箱、任务、草稿）
```

- **去中心化**：无中央调度器——Agent 各自运行在独立的 goroutine 中，直接调用 `Room.Send()`。
- **轮次循环**：每个 Agent 观察房间快照，通过 LLM 推理，然后提交动作。
- **任务板**：ACCEPT_TASK → SEND 进度 → COMPLETE_TASK 生命周期，含去重和过期检测。

## 运行演示

设置 DeepSeek API 密钥：

```bash
export DEEPSEEK_API_KEY="your-api-key"
```

### 报数游戏

```bash
go run ./cmd/counting-game/ --agents=4 --duration=20s
```

多个 Agent 在无中心协调的情况下协作从 1 开始递增报数。房间的新鲜度校验机制防止重复报数。

### 任务团队

```bash
go run ./cmd/task-team/ --max-duration=120s
```

三个基于角色的 Agent（架构师、开发者、QA）通过任务板生命周期协作构建用户管理 API。

## 环境要求

- Go 1.24+
- DeepSeek API 密钥

## 许可证

MIT
