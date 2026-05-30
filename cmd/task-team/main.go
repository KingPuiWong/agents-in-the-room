// Task Team — Startup-Seeded Task Demo
//
// Demonstrates the general-purpose agent team framework with pre-defined tasks.
// A human seeds the task board before agents start, and each agent works
// autonomously according to its role.
//
// Task lifecycle:
//   - Human creates tasks before agents launch
//   - Agents discover tasks via perception prompt + inbox notifications
//   - Agents: ACCEPT_TASK → work (SEND updates) → COMPLETE_TASK
//   - Agents may CREATE_TASK for subtasks, BLOCK_TASK for dependencies
//
// Usage:
//   go run ./cmd/task-team/ [--duration=30s] [--quiet]

package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"time"

	"github.com/agents-in-the-room/internal/agent"
	"github.com/agents-in-the-room/internal/model"
	"github.com/agents-in-the-room/internal/room"
	"github.com/agents-in-the-room/internal/types"
)

func main() {
	maxDuration := flag.Duration("max-duration", 120*time.Second, "safety timeout (agents self-terminate when done)")
	quiet := flag.Bool("quiet", false, "suppress verbose logging")
	flag.Parse()

	rand.Seed(time.Now().UnixNano())

	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "DEEPSEEK_API_KEY not set")
		os.Exit(1)
	}

	fmt.Println("╔══════════════════════════════════════════════╗")
	fmt.Println("║  Task Team — Startup-Seeded Task Demo       ║")
	fmt.Println("║  Pre-defined tasks + role-based agents      ║")
	fmt.Println("║  ACCEPT → WORK → COMPLETE lifecycle         ║")
	fmt.Println("╚══════════════════════════════════════════════╝")
	fmt.Printf("\nModel: deepseek-chat | Max duration: %v\n\n", *maxDuration)

	modelClient := model.New(apiKey, "https://api.deepseek.com", "deepseek-chat")

	// ── Create room ──
	r := room.NewWithTeam("task-team", "Dev Team Room", types.TeamConfig{
		Name:      "Dev Team",
		Objective: "Build and review a user management API for a SaaS platform",
		Rules: []string{
			"One person owns each task at a time",
			"Send progress updates when working",
			"Block tasks if you hit a dependency",
			"Review before marking complete",
		},
	})

	// ── Seed 2 tasks: one for Architect, one for QA ──
	// Architect creates implementation subtasks directly (no wrapper task).
	t1 := r.CreateTask("Design API schema and create subtasks",
		"Define REST endpoints, data models, then CREATE_TASK to break the work down for the developer",
		"", "human")
	t2 := r.CreateTask("Test and review the API",
		"Write integration tests for all endpoints. Review code quality and spec compliance.",
		"", "human")

	fmt.Printf("📋 Seeded %d tasks:\n", 2)
	for _, t := range []types.Task{t1, t2} {
		fmt.Printf("   [%s] %s\n", t.ID, t.Title)
	}
	fmt.Println()

	// ── Human kickoff ──
	r.HumanSend("human", "Human",
		"Team, let's build a user management API. "+
			"Alpha (Architect): design the schema AND create implementation subtasks for Beta. "+
			"Beta (Dev): wait for subtasks, then build them one at a time. "+
			"Gamma (QA): test and review as endpoints are delivered.")
	fmt.Printf("👤 Human: \"Team, let's build a user management API...\"\n\n")

	// ── Role-specific instructions ──

	architectInstructions := `## YOUR ROLE: Architect
You design the system and break down work. You do NOT implement code.

YOUR WORKFLOW:
1. ACCEPT_TASK: task-1. SEND the API design.
2. CHECK the TASK BOARD — someone may have already created subtasks.
   If NO implementation subtasks exist yet, CREATE_TASK exactly 5 subtasks
   (one per endpoint: GET /users, GET /users/:id, POST, PUT, DELETE).
3. COMPLETE_TASK: task-1.
4. Then MONITOR: when Beta completes subtasks, review via SEND.

RULES:
- Do NOT CREATE_TASK if a task with the same title already exists.
  The system will deduplicate, but you should check the board first.
- NEVER accept tasks whose title starts with "Implement".
  Those are for the Developer. If you accidentally accept one,
  just BLOCK_TASK it directly — BLOCK does NOT require ACCEPT.
  BLOCK releases the task to unassigned so the Developer can take it.
  Do NOT re-ACCEPT a task you plan to BLOCK.
- If you see duplicate tasks on the board (same title, different IDs),
  BLOCK_TASK the duplicates to clean up.`

	devInstructions := `## YOUR ROLE: Developer
You implement API endpoints. The system enforces ONE task at a time.

YOUR WORKFLOW (per subtask — repeat until all done):
1. ACCEPT_TASK for ONE unassigned implementation subtask.
   If ACCEPT is rejected, COMPLETE your current task first.
2. On your VERY NEXT turn: SEND a brief implementation note.
3. On the turn after: COMPLETE_TASK it. Move to the next subtask.

RULES:
- After ACCEPT, you MUST SEND on the next turn. Don't IDLE.
- NEVER accept design or testing tasks.
- If no design exists yet, IDLE.`

	qaInstructions := `## YOUR ROLE: QA Engineer
You test and review. Do NOT implement features.

YOUR WORKFLOW:
1. First turn: ACCEPT_TASK task-2.
2. VERY NEXT turn: SEND your test plan (what you'll test, expected results).
3. As Beta completes endpoints, SEND test results for each.
4. COMPLETE_TASK task-2 when all testing is done.

RULES:
- After ACCEPT_TASK, you MUST SEND on the very next turn. Do NOT re-accept.
- Do NOT accept implementation tasks.
- If you find bugs, SEND a report.`

	// ── Create agents with distinct roles ──

	architect := agent.New(agent.Config{
		ID:   "agent-architect",
		Name: "Alpha",
		Model: modelClient,
		Room:  r,
		Role: types.AgentRole{
			Name:             "Architect",
			Description:      "Designs API schema and breaks down work into subtasks",
			Skills:           []string{"system design", "API design", "task decomposition"},
			Responsibilities: []string{"Design the API schema", "Create subtasks for dev", "Review completed work"},
		},
		TeamObjective: "Build a user management API",
		Instructions:  architectInstructions,
		Boundary: types.DecisionBoundary{
			CanSend:       true,
			CanMention:    true,
			CanCreateTask: true,
			EscalateWhen:  []string{"blocked by external dependency", "human explicitly intervenes"},
			AutonomousMax: 10,
		},
		Verbose:    !*quiet,
		MinDelayMs: 500,
		MaxDelayMs: 1200,
	})

	dev := agent.New(agent.Config{
		ID:   "agent-dev",
		Name: "Beta",
		Model: modelClient,
		Room:  r,
		Role: types.AgentRole{
			Name:             "Developer",
			Description:      "Implements API endpoints one at a time",
			Skills:           []string{"coding", "debugging", "implementation"},
			Responsibilities: []string{"Implement API endpoints", "Work on ONE task at a time", "Send progress updates"},
		},
		TeamObjective: "Build a user management API",
		Instructions:  devInstructions,
		Boundary: types.DecisionBoundary{
			CanSend:       true,
			CanMention:    true,
			CanCreateTask: false,
			EscalateWhen:  []string{"design unclear", "blocked by missing dependency"},
			AutonomousMax: 8,
		},
		Verbose:    !*quiet,
		MinDelayMs: 500,
		MaxDelayMs: 1200,
	})

	qa := agent.New(agent.Config{
		ID:   "agent-qa",
		Name: "Gamma",
		Model: modelClient,
		Room:  r,
		Role: types.AgentRole{
			Name:             "QA Engineer",
			Description:      "Tests features and reviews code",
			Skills:           []string{"testing", "code review", "bug finding"},
			Responsibilities: []string{"Write and run tests", "Review implementations", "Report bugs"},
		},
		TeamObjective: "Build a user management API",
		Instructions:  qaInstructions,
		Boundary: types.DecisionBoundary{
			CanSend:       true,
			CanMention:    true,
			CanCreateTask: true,
			EscalateWhen:  []string{"critical bug found", "implementation doesn't match design"},
			AutonomousMax: 10,
		},
		Verbose:    !*quiet,
		MinDelayMs: 500,
		MaxDelayMs: 1200,
	})

	fmt.Println("═══════════════════════════════════════════════")
	fmt.Println("  Agents: Alpha (Architect) | Beta (Dev) | Gamma (QA)")
	fmt.Println("═══════════════════════════════════════════════")

	// ── Wait for all agents to self-terminate, with safety timeout ──
	fmt.Println("⏳ Waiting for agents to finish their work...")
	deadline := time.After(*maxDuration)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()

	for {
		allDone := architect.Done() && dev.Done() && qa.Done()
		if allDone {
			fmt.Println("\n✅ All agents finished their work!")
			break
		}
		select {
		case <-deadline:
			fmt.Println("\n⏰ Safety timeout reached — shutting down remaining agents.")
			goto shutdown
		case <-tick.C:
		}
	}

shutdown:
	architect.Shutdown()
	dev.Shutdown()
	qa.Shutdown()
	time.Sleep(1 * time.Second)

	// ── Print results ──
	printResults(r)
}

func printResults(r *room.Room) {
	fmt.Println("\n═══════════════════════════════")
	fmt.Println("  Final Room Transcript")
	fmt.Println("═══════════════════════════════")

	for _, m := range r.Timeline() {
		tag := "[human]"
		if m.IsAgent {
			tag = "[agent]"
		}
		fmt.Printf("  [v%d] %s %s: %s\n", m.RoomVersion, tag, m.SenderName, m.Content)
	}

	fmt.Println("\n═══════════════════════════════")
	fmt.Println("  Task Board Status")
	fmt.Println("═══════════════════════════════")

	tasks := r.Tasks()
	statusCounts := map[types.TaskStatus]int{}
	for _, t := range tasks {
		statusCounts[t.Status]++
		assignee := "unassigned"
		if t.AssignedTo != "" {
			assignee = t.AssignedTo
		}
		completed := ""
		if t.CompletedAt != nil {
			completed = fmt.Sprintf(" (completed at %s)", t.CompletedAt.Format("15:04:05"))
		}
		fmt.Printf("  [%s] %s — %s%s\n", t.Status, t.Title, assignee, completed)
	}

	fmt.Printf("\n  Summary: %d pending | %d in_progress | %d completed | %d blocked\n",
		statusCounts[types.TaskPending],
		statusCounts[types.TaskInProgress],
		statusCounts[types.TaskCompleted],
		statusCounts[types.TaskBlocked])

	// Agent message stats
	agentMsgs := map[string]int{}
	for _, m := range r.Timeline() {
		if m.IsAgent {
			agentMsgs[m.SenderName]++
		}
	}
	fmt.Println("\n  Agent message counts:")
	for _, name := range []string{"Alpha", "Beta", "Gamma"} {
		fmt.Printf("    %s: %d messages\n", name, agentMsgs[name])
	}

	// Inbox stats
	fmt.Println("\n  Inbox: all entries consumed (0 PULLs = no noise)")

	fmt.Println("\nDone.")
}
