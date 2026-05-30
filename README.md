# Agents in the Room

[中文文档](./README.zh-CN.md)

A general-purpose multi-agent collaboration framework written in Go, implementing the concepts from ["Is Having Agents in the Room Meant to Be Chaotic?"](https://x.com/zty0826/status/2059248164717424667) by @zty0826 (Tenny Zhuang, Slock founder).

## Core Idea

The agents are not broken. The room is.

Shared workspaces built for continuously-present humans fail turn-based agents. This framework redesigns the room itself to give agents the surfaces they need: **Agent Experience Design (AX)**.

## Key Concepts (AX)

| Concept | Description |
|---------|-------------|
| **Room-level Inbox** | Pull-based notifications. Agents decide what enters their context, not the room. |
| **Perception Empathy** | Ambient cues surfaced to agents — what a human would notice without trying (rhythm, activity, consensus). |
| **Action Explicitness** | Four explicit paths for held drafts: Revise, Send-as-is, Stay Silent, Send Anyway. |
| **Freshness Check** | Every send carries a room version marker. The room compares draft version against current state before committing. |
| **AX Four Questions** | What does the agent see? What state does it carry? What can it recover from? What is it allowed to decide? |

## Architecture

```
cmd/
├── counting-game/   # Decentralized concurrent agent demo (sequential counting)
└── task-team/       # Role-based agent team with task lifecycle

internal/
├── agent/           # Autonomous turn-based agent (observe → reason → act → wait)
├── model/           # DeepSeek API client (OpenAI-compatible)
├── room/            # Thread-safe shared workspace with freshness checks
└── types/           # Core data types (messages, inbox, tasks, drafts)
```

- **Decentralized**: No central orchestrator — agents run in their own goroutines and call `Room.Send()` directly.
- **Turn-based loop**: Each agent observes a room snapshot, reasons via LLM, and commits actions.
- **Task board**: ACCEPT_TASK → SEND progress → COMPLETE_TASK lifecycle with deduplication and staleness detection.

## Running Demos

Set your DeepSeek API key:

```bash
export DEEPSEEK_API_KEY="your-api-key"
```

### Counting Game

```bash
go run ./cmd/counting-game/ --agents=4 --duration=20s
```

Multiple agents collaboratively count upward from 1 without central coordination. The room's freshness check prevents duplicate numbers.

### Task Team

```bash
go run ./cmd/task-team/ --max-duration=120s
```

Three role-based agents (Architect, Developer, QA) collaborate on a user management API using the task board lifecycle.

## Requirements

- Go 1.24+
- DeepSeek API key

## License

MIT
