// Counting Game — Truly Decentralized Concurrent Agent Demo
//
// Each agent runs in its own goroutine, directly interacts with the shared room.
// No central orchestrator. The room handles freshness checks and the inbox.
//
// This demo tests the general-purpose agent team framework's ability to handle
// a coordination-heavy task (sequential counting) without central control.
//
// Demonstrates all concepts from "Is Having Agents in the Room Meant to Be Chaotic?":
//   - Room-level Inbox (pull-based, one inbox per room)
//   - Perception Empathy (ambient cues surfaced to agents)
//   - Action Explicitness (four explicit paths for held drafts)
//   - AX four questions answered per interface
//   - Decentralized: agents call Room.Send() directly
//
// The counting game instructions are injected via Config.Instructions —
// the core framework (internal/) has no game-specific logic.
//
// Usage:
//   go run ./cmd/counting-game/ [--duration=20s] [--agents=4] [--quiet]
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/agents-in-the-room/internal/agent"
	"github.com/agents-in-the-room/internal/model"
	"github.com/agents-in-the-room/internal/room"
	"github.com/agents-in-the-room/internal/types"
)

func main() {
	duration := flag.Duration("duration", 20*time.Second, "session duration")
	agentCount := flag.Int("agents", 4, "number of concurrent agents")
	quiet := flag.Bool("quiet", false, "suppress verbose logging")
	flag.Parse()

	rand.Seed(time.Now().UnixNano())

	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "DEEPSEEK_API_KEY not set")
		os.Exit(1)
	}

	fmt.Println("╔══════════════════════════════════════════════╗")
	fmt.Println("║  Counting Game — Decentralized Agent Demo   ║")
	fmt.Println("║  Room-level Inbox + Perception Empathy      ║")
	fmt.Println("║  AX: 4 Questions + 4 Explicit Paths         ║")
	fmt.Println("║  General-Purpose Agent Team Framework       ║")
	fmt.Println("╚══════════════════════════════════════════════╝")
	fmt.Printf("\nModel: deepseek-chat | Agents: %d | Duration: %v\n\n", *agentCount, *duration)

	modelClient := model.New(apiKey, "https://api.deepseek.com", "deepseek-chat")

	// ── Create room with team config ──
	r := room.NewWithTeam("counting-game", "Counting Game Room", types.TeamConfig{
		Name:      "Counting Team",
		Objective: "Count upward from 1 in sequence. Each player says the next number. No duplicates, no skips.",
		Rules: []string{
			"Only one person should say each number",
			"Numbers must be strictly increasing",
			"Wait for others — don't rush",
		},
	})

	// ── Human starts the game ──
	r.HumanSend("human", "Human", "Let's play the counting game! Count upward from 1. Numbers must be increasing and unique. Go!")
	fmt.Printf("👤 Human: \"Let's play the counting game...\"\n\n")

	// ── Game-specific instructions injected into each agent ──
	// This is where all game logic lives — NOT in the core framework.
	gameInstructions := `## COUNTING GAME RULES
You are playing a cooperative counting game. Count upward from 1.
- Look at the last number in RECENT MESSAGES. Say the NEXT number.
- If someone already said the number you planned → IDLE.
- IMPORTANT: If YOUR NAME is the last agent who spoke, IDLE.
  This prevents back-to-back counting — let others participate.
- If the same 2 agents have been alternating, consider IDLEing so new agents join.
- Example: you see "Delta: 3" → if you are Delta, IDLE. Otherwise SEND: 4.
- Be quick — if you see a chance to count and you haven't just spoken, do it.`

	// ── Create autonomous agents ──
	names := []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"}
	if *agentCount > len(names) {
		*agentCount = len(names)
	}

	var agents []*agent.Agent
	for i := 0; i < *agentCount; i++ {
		cfg := agent.Config{
			ID:   fmt.Sprintf("agent-%d", i),
			Name: names[i],
			Model: modelClient,
			Room:  r,
			Role: types.AgentRole{
				Name:        "Counter",
				Description: "Counts numbers in sequence with the team",
				Skills:      []string{"counting", "turn-taking", "pattern recognition"},
				Responsibilities: []string{
					"Say the next number when it's your turn",
					"Avoid duplicate numbers",
				},
			},
			TeamObjective: "Count upward from 1 without duplicates or skips",
			Instructions:  gameInstructions,
			Boundary: types.DecisionBoundary{
				CanSend:       true,
				CanMention:    true,
				CanCreateTask: false,
				EscalateWhen:  []string{"conflict between agents", "human explicitly asks for help"},
				AutonomousMax: 5,
			},
			Verbose:    !*quiet,
			MinDelayMs: 300,
			MaxDelayMs: 800,
		}
		ag := agent.New(cfg)
		agents = append(agents, ag)
	}

	fmt.Println("═══════════════════════════════════════════════")
	fmt.Println("  Agents running independently (no orchestrator)")
	fmt.Println("═══════════════════════════════════════════════")

	// ── Run for duration ──
	time.Sleep(*duration)

	// ── Shutdown ──
	for _, ag := range agents {
		ag.Shutdown()
	}
	time.Sleep(1 * time.Second) // let any pending sends complete

	// ── Print results ──
	printResults(r)
}

func printResults(r *room.Room) {
	fmt.Println("\n═══════════════════════════════")
	fmt.Println("  Final Room Transcript")
	fmt.Println("═══════════════════════════════")

	var nums []string
	for _, m := range r.Timeline() {
		tag := "[human]"
		if m.IsAgent {
			tag = "[agent]"
			nums = append(nums, m.Content)
		}
		fmt.Printf("  [v%d] %s %s: %s\n", m.RoomVersion, tag, m.SenderName, m.Content)
	}

	fmt.Println("\n═══════════════════════════════")
	fmt.Println("  Collision Analysis")
	fmt.Println("═══════════════════════════════")

	// Check for duplicates
	seen := make(map[string][]string)
	for _, n := range nums {
		content := strings.TrimSpace(n)
		seen[content] = append(seen[content], content)
	}

	dups := 0
	for content, entries := range seen {
		if len(entries) > 1 {
			dups++
			fmt.Printf("  ⚡ DUPLICATE: %q appeared %d times\n", content, len(entries))
		}
	}
	if dups == 0 {
		fmt.Println("  ✅ No collisions! Room freshness check prevented stale writes.")
	} else {
		fmt.Printf("  ❌ %d collision(s).\n", dups)
	}

	fmt.Printf("\n  Sequence: %v\n", nums)

	// Check monotonic (only agent numeric messages) — compare as integers, not strings
	var agentNums []string
	for _, m := range r.Timeline() {
		if m.IsAgent {
			agentNums = append(agentNums, m.Content)
		}
	}
	monotonic := true
	for i := 1; i < len(agentNums); i++ {
		a, errA := strconv.Atoi(strings.TrimSpace(agentNums[i-1]))
		b, errB := strconv.Atoi(strings.TrimSpace(agentNums[i]))
		if errA != nil || errB != nil || b <= a {
			monotonic = false
			break
		}
	}
	if monotonic {
		fmt.Println("  ✅ Monotonically increasing.")
	} else {
		fmt.Println("  ❌ Not monotonic — agents spoke out of order.")
	}

	fmt.Println("\nDone.")
}
