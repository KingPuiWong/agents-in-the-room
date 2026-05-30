// Package agent implements autonomous turn-based agents that interact directly
// with a shared room. No central orchestrator — each agent is its own goroutine.
//
// Implements the article's core concepts:
//   - Turn-based loop: observe → reason → act → wait
//   - Direct room interaction: Send() goes straight to the room
//   - Perception Empathy: ambient cues surfaced in the observation prompt
//   - Action Explicitness: four explicit paths when a draft is held
//   - AX four questions answered per interface
//
// General-purpose agent team support:
//   - Configurable role, team objective, and custom instructions
//   - Task lifecycle: ACCEPT_TASK, COMPLETE_TASK, BLOCK_TASK, CREATE_TASK
//   - Team context surfaced in every observation
package agent

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agents-in-the-room/internal/model"
	"github.com/agents-in-the-room/internal/room"
	"github.com/agents-in-the-room/internal/types"
)

// Agent is an autonomous agent running in its own goroutine.
// It observes the room, decides actions, and sends directly to the room.
// No central orchestrator — the room handles all coordination.
type Agent struct {
	id   string
	name string

	role          types.AgentRole // agent's role definition
	teamObjective string          // what the team is working on
	instructions  string          // custom behavior instructions (optional)

	model *model.Client
	rm    *room.Room

	state    types.AgentState       // AX Q2: state carried between invocations
	boundary types.DecisionBoundary // AX Q4: what is it allowed to decide?

	turnCount atomic.Int64
	verbose   bool

	// graceful self-termination
	done      atomic.Bool
	idleStreak atomic.Int64 // consecutive IDLEs without any action

	// lifecycle
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// backoff
	minDelayMs int
	maxDelayMs int
	backoff    atomic.Int64

	// log buffer: collect cycle output, flush atomically under logMu
	logBuf []string
}

// Config holds agent creation parameters.
type Config struct {
	ID            string
	Name          string
	Model         *model.Client
	Room          *room.Room
	Role          types.AgentRole       // agent's role definition (optional)
	TeamObjective string                // shared team objective
	Instructions  string                // custom behavior instructions appended to system prompt
	Boundary      types.DecisionBoundary // AX Q4
	Verbose       bool
	MinDelayMs    int
	MaxDelayMs    int
}

// New creates an autonomous agent and starts its main loop.
func New(cfg Config) *Agent {
	ctx, cancel := context.WithCancel(context.Background())

	if cfg.MinDelayMs == 0 {
		cfg.MinDelayMs = 800
	}
	if cfg.MaxDelayMs == 0 {
		cfg.MaxDelayMs = 2000
	}

	a := &Agent{
		id:            cfg.ID,
		name:          cfg.Name,
		model:         cfg.Model,
		rm:            cfg.Room,
		role:          cfg.Role,
		teamObjective: cfg.TeamObjective,
		instructions:  cfg.Instructions,
		boundary:      cfg.Boundary,
		verbose:       cfg.Verbose,
		state: types.AgentState{
			AgentID:         cfg.ID,
			Name:            cfg.Name,
			PullCursor:      "",
			LastSeenVersion: 0,
		},
		ctx:        ctx,
		cancel:     cancel,
		minDelayMs: cfg.MinDelayMs,
		maxDelayMs: cfg.MaxDelayMs,
	}

	// Register with the room for @mention resolution
	cfg.Room.RegisterAgent(cfg.ID, cfg.Name)

	a.wg.Add(1)
	go a.loop()

	return a
}

// ID returns the agent identifier.
func (a *Agent) ID() string   { return a.id }
func (a *Agent) Name() string { return a.name }

// Shutdown gracefully stops the agent's loop.
func (a *Agent) Shutdown() {
	a.cancel()
	a.wg.Wait()
}

// ---------------------------------------------------------------------------
// Main loop — observe → reason → act → wait
// ---------------------------------------------------------------------------

func (a *Agent) loop() {
	defer a.wg.Done()

	for {
		select {
		case <-a.ctx.Done():
			return
		default:
		}

		// Exit early if agent has signalled DONE.
		if a.done.Load() {
			return
		}

		// Gentle backoff: slow down after held drafts, but don't escalate too fast.
		// Exponential backoff creates a monopoly — successful agents race ahead
		// while held-draft agents get increasingly punished.
		bl := a.backoff.Load()
		baseDelay := a.minDelayMs + int(bl)*300 // additive, not exponential
		if baseDelay > a.minDelayMs*3 {
			baseDelay = a.minDelayMs * 3 // cap at 3x, not 16x
		}
		delay := time.Duration(baseDelay+rand.Intn(a.maxDelayMs-a.minDelayMs+1)) * time.Millisecond

		select {
		case <-a.ctx.Done():
			return
		case <-time.After(delay):
		}

		a.oneCycle()
	}
}

// oneCycle executes one observation→reasoning→action cycle.
// All log output for this cycle is collected and flushed atomically
// so concurrent agent goroutines don't interleave log lines.
func (a *Agent) oneCycle() {
	a.logBuf = nil // reset
	turn := a.turnCount.Add(1)

	// ── AX Q1: What does the agent see at the moment of action? ──
	snapshot := a.rm.Snapshot(a.id)

	a.logf("\n┌─ [%s] Turn %d (room v%d) ─┐", a.name, turn, snapshot.RoomVersion)

	// ── Perception Empathy: build the observation prompt ──
	prompt := a.buildPerceptionPrompt(snapshot)

	// ── Reason: ask the model ──
	response, err := a.model.Chat(a.systemPrompt(), prompt)
	if err != nil {
		a.logf("  Model error: %v", err)
		a.flushLog()
		return
	}
	a.logf("  Model: %s", truncate(strings.TrimSpace(response), 150))

	// ── Parse & Execute ──
	a.parseAndExecute(response, snapshot.RoomVersion)
	a.flushLog()
}

// ---------------------------------------------------------------------------
// Parse & Execute
// ---------------------------------------------------------------------------

func (a *Agent) parseAndExecute(response string, roomVersion int64) {
	response = strings.TrimSpace(response)

	// Extract working memory (AX Q2: state between invocations)
	if idx := strings.Index(strings.ToUpper(response), "MEMORY:"); idx >= 0 {
		a.state.WorkingMemory = strings.TrimSpace(response[idx+7:])
		response = strings.TrimSpace(response[:idx])
	}

	// Process each line independently — supports multi-command responses.
	// e.g. "PULL inbox-3\nPULL inbox-4\nSEND: 6" → all three executed.
	lines := strings.Split(response, "\n")
	hadAction := false
	productiveAction := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		action, productive := a.executeLine(line, roomVersion)
		if action {
			hadAction = true
		}
		if productive {
			productiveAction = true
		}
	}

	if !hadAction {
		a.logf("  → (no actionable line)")
	}

	// Auto-done: if agent has no remaining work after enough unproductive turns.
	// But only exit if the team is ALSO idle — don't bail while others are working.
	if productiveAction {
		a.idleStreak.Store(0)
	} else {
		strk := a.idleStreak.Add(1)
		hasWork := a.hasRemainingWork()
		teamActive := a.rm.IsTeamActive(20 * time.Second)
		if !hasWork && !teamActive && strk >= 5 {
			a.done.Store(true)
			a.logf("  🏁 Auto-DONE — no tasks + team quiet for %d turns", strk)
		} else if !hasWork && teamActive && strk >= 5 {
			a.state.LastActionHint = fmt.Sprintf("You have no tasks but the team is still active. Wait — someone may create work for you. (idle streak: %d)", strk)
		}
	}

	// Update state
	a.state.LastSeenAt = time.Now()
	a.state.LastSeenVersion = roomVersion
}

// executeLine processes a single command line. Returns (actionTaken, productiveAction).
// Productive actions (SEND, COMPLETE, CREATE, successful ACCEPT) reset the idle streak.
// Non-productive actions (IDLE, idempotent re-accept, failed accept) do NOT reset.
func (a *Agent) executeLine(line string, roomVersion int64) (bool, bool) {
	upper := strings.ToUpper(line)

	switch {
	case strings.HasPrefix(upper, "PULL"):
		id := strings.TrimSpace(line[4:])
		if strings.Contains(id, " ") {
			id = strings.SplitN(id, " ", 2)[0]
		}
		if entry, ok := a.rm.PullInboxEntry(a.id, id); ok {
			a.state.PullCursor = entry.ID
			detail, _ := a.rm.InboxEntryDetail(id)
			if a.state.WorkingMemory != "" {
				a.state.WorkingMemory += "\n"
			}
			a.state.WorkingMemory += fmt.Sprintf("[pulled inbox] %s", detail)
			a.logf("  → Pulled & ingested: %s", truncate(entry.Summary, 80))
		} else {
			a.state.LastActionHint = "Inbox entry not found. Check the TASK BOARD instead."
			a.logf("  → Inbox entry %s not found", id)
		}
		return true, false // PULL is not productive

	case strings.HasPrefix(upper, "SEND:"):
		content := strings.TrimSpace(line[5:])
		a.trySend(content, roomVersion)
		return true, true // SEND is productive

	case strings.HasPrefix(upper, "ACCEPT_TASK:"):
		taskID := strings.TrimSpace(line[12:])
		productive := a.handleAcceptTask(taskID)
		return true, productive

	case strings.HasPrefix(upper, "COMPLETE_TASK:"):
		taskID := strings.TrimSpace(line[14:])
		a.handleCompleteTask(taskID)
		return true, true

	case strings.HasPrefix(upper, "BLOCK_TASK:"):
		taskID := strings.TrimSpace(line[11:])
		a.handleBlockTask(taskID)
		return true, true

	case strings.HasPrefix(upper, "CREATE_TASK:"):
		a.handleCreateTask(strings.TrimSpace(line[12:]))
		return true, true

	case strings.HasPrefix(upper, "DONE"):
		a.done.Store(true)
		a.logf("  🏁 DONE — agent finished its work")
		return true, true

	case strings.HasPrefix(upper, "IDLE"):
		// Nudge if agent has an active task but chose to IDLE.
		for _, t := range a.rm.Tasks() {
			if t.Status == types.TaskInProgress && t.AssignedTo == a.id {
				a.state.LastActionHint = fmt.Sprintf("You IDLEd but you own task %s. On your next turn: SEND progress or COMPLETE_TASK.", t.ID)
				break
			}
		}
		a.logf("  → Idle")
		return true, false // IDLE is not productive

	case strings.HasPrefix(upper, "MEMORY:"):
		return false, false

	default:
		return false, false
	}
}

// ---------------------------------------------------------------------------
// Task handlers
// ---------------------------------------------------------------------------

func (a *Agent) handleAcceptTask(taskID string) bool {
	// Reject if task is completed — can't accept what's done.
	for _, t := range a.rm.Tasks() {
		if t.ID == taskID && t.Status == types.TaskCompleted {
			a.state.LastActionHint = fmt.Sprintf("Task %s is already completed.", taskID)
			a.logf("  → Cannot accept task %s — it's already completed", taskID)
			return false
		}
	}

	// Idempotent: if already accepted by this agent, don't re-accept.
	for _, t := range a.rm.Tasks() {
		if t.ID == taskID && t.Status == types.TaskInProgress && t.AssignedTo == a.id {
			a.state.LastActionHint = fmt.Sprintf("You already own task %s. Do NOT re-accept. SEND progress or COMPLETE_TASK.", taskID)
			a.logf("  → Task %s already accepted (idempotent)", taskID)
			return false // NOT productive
		}
	}

	// Enforce ONE task at a time
	activeCount := 0
	for _, t := range a.rm.Tasks() {
		if t.Status == types.TaskInProgress && t.AssignedTo == a.id {
			activeCount++
		}
	}
	if activeCount >= 1 {
		a.state.LastActionHint = fmt.Sprintf("Cannot accept %s — you have an active task. COMPLETE it first, then accept a new one.", taskID)
		a.logf("  → Cannot accept %s — already have %d task(s) in progress. COMPLETE one first.", taskID, activeCount)
		return false // NOT productive
	}

	assignedTo := a.id
	_, err := a.rm.UpdateTask(types.TaskUpdate{
		TaskID:     taskID,
		NewStatus:  types.TaskInProgress,
		AssignedTo: &assignedTo,
		Comment:    fmt.Sprintf("%s accepted this task", a.name),
	})
	if err != nil {
		a.state.LastActionHint = fmt.Sprintf("Failed to accept task %s: %v", taskID, err)
		a.logf("  → AcceptTask error: %v", err)
		return false // NOT productive
	}
	a.state.LastActionHint = fmt.Sprintf("You just accepted task %s. On your NEXT turn: SEND a progress update. Then COMPLETE_TASK.", taskID)
	a.logf("  → ACCEPTED task %s", taskID)
	return true // PRODUCTIVE
}

func (a *Agent) handleCompleteTask(taskID string) {
	_, err := a.rm.UpdateTask(types.TaskUpdate{
		TaskID:    taskID,
		NewStatus: types.TaskCompleted,
		Comment:   fmt.Sprintf("%s completed this task", a.name),
	})
	if err != nil {
		a.state.LastActionHint = fmt.Sprintf("Failed to complete task %s: %v", taskID, err)
		a.logf("  → CompleteTask error: %v", err)
		return
	}
	a.state.LastActionHint = fmt.Sprintf("You completed task %s. Now ACCEPT your next unassigned task from the board.", taskID)
	a.logf("  → COMPLETED task %s", taskID)
}

func (a *Agent) handleBlockTask(taskID string) {
	// When blocking, also release ownership — the task goes back to unassigned.
	// This prevents the "ACCEPT → BLOCK → ACCEPT → BLOCK" deadlock pattern.
	emptyStr := ""
	_, err := a.rm.UpdateTask(types.TaskUpdate{
		TaskID:     taskID,
		NewStatus:  types.TaskBlocked,
		AssignedTo: &emptyStr, // release ownership
		Comment:    fmt.Sprintf("%s blocked this task", a.name),
	})
	if err != nil {
		a.state.LastActionHint = fmt.Sprintf("Failed to block task %s: %v", taskID, err)
		a.logf("  → BlockTask error: %v", err)
		return
	}
	a.state.LastActionHint = fmt.Sprintf("Task %s blocked and released. Someone else should pick it up.", taskID)
	a.logf("  → BLOCKED task %s (released)", taskID)
}

func (a *Agent) handleCreateTask(args string) {
	// Format: "title | description" or just "title"
	parts := strings.SplitN(args, "|", 2)
	title := strings.TrimSpace(parts[0])
	desc := ""
	if len(parts) > 1 {
		desc = strings.TrimSpace(parts[1])
	}
	task := a.rm.CreateTask(title, desc, "", a.id)
	if strings.EqualFold(task.Title, title) && task.CreatedBy != a.id {
		a.logf("  → Task %q already exists (dedup, created by %s)", title, task.CreatedBy)
	} else if task.Status != types.TaskPending {
		a.logf("  → Task %q already exists as [%s] (dedup)", title, task.Status)
	} else {
		a.logf("  → CREATED task %s: %q", task.ID, title)
	}
}

// ---------------------------------------------------------------------------
// Send → Room (decentralized, no orchestrator)
// ---------------------------------------------------------------------------

func (a *Agent) trySend(content string, draftVersion int64) {
	a.logf("  → Trying SEND (v%d): %q", draftVersion, truncate(content, 60))

	result := a.rm.Send(a.id, a.name, content, draftVersion)

	if result.Committed {
		// Success — reset backoff
		a.backoff.Store(0)
		a.state.LastActionHint = "" // clear hint; agent acted successfully
		a.logf("  ✅ COMMITTED (room v%d)", result.Message.RoomVersion)

		// No room_update inbox entry — ordinary messages belong in RECENT MESSAGES.
		// Inbox is reserved for attention signals: @mentions, replies, task assignments.
		return
	}

	// Draft was held — handle with four explicit paths
	a.backoff.Add(1) // slow down
	a.logf("  ⚠ DRAFT HELD (v%d → v%d)", draftVersion, a.rm.Version())
	a.logf("  %s", result.Freshness.ChangeSummary)

	action := a.resolveHeldDraft(result.Held, result.Freshness)
	a.executeResolution(action, result.Held)
}

// ---------------------------------------------------------------------------
// Held Draft Resolution — four explicit paths (Action Explicitness)
// ---------------------------------------------------------------------------

func (a *Agent) resolveHeldDraft(d *types.HeldDraft, freshness types.FreshnessResult) types.DraftAction {
	// Capture a fresh snapshot so the model sees current room state
	snapshot := a.rm.Snapshot(a.id)

	// AX Q3: Recovery surface — tell the agent what went wrong and what it can do
	recovery := &types.RecoveryInfo{
		Reason:      "Draft was held by freshness check — the room changed while you were composing",
		Recoverable: true,
		NextAction:  "Choose one of four explicit paths: REVISE, SEND_AS_IS, STAY_SILENT, or SEND_ANYWAY",
		HelpContext: freshness.ChangeSummary,
	}

	// AX Q4: Decision boundary — remind the agent what it's allowed to do
	decisionCtx := fmt.Sprintf("You are allowed to: send=%v, mention=%v. Escalate when: %v",
		a.boundary.CanSend, a.boundary.CanMention, a.boundary.EscalateWhen)

	prompt := buildDraftPrompt(d, freshness, recovery, decisionCtx, snapshot)
	a.logf("  Asking agent to choose among 4 explicit paths...")

	response, err := a.model.Chat(a.systemPrompt(), prompt)
	if err != nil {
		a.logf("  Model error during resolution: %v; defaulting to STAY_SILENT", err)
		return types.DraftStaySilent
	}

	action, newContent := parseDraftDecision(response)
	a.logf("  Agent chose: %s", action)

	if action == types.DraftRevise && newContent != "" {
		d.Content = newContent
	}
	return action
}

func (a *Agent) executeResolution(action types.DraftAction, d *types.HeldDraft) {
	switch action {
	case types.DraftRevise:
		// REVISE: go through freshness check again — the room may have changed
		// while the model was generating the revision.
		result := a.rm.SendHeldDraft(a.id, a.name, d)
		if result.Committed {
			a.backoff.Store(0)
			a.logf("  ✅ REVISED & COMMITTED (room v%d): %q", result.Message.RoomVersion, truncate(result.Message.Content, 60))
		} else {
			// Revision also stale — too many changes, stay silent
			a.logf("  ⚠ REVISED draft held again — staying silent")
		}

	case types.DraftSendAsIs:
		// Try again through Send (will check freshness again)
		result := a.rm.Send(a.id, a.name, d.Content, d.RoomVersion)
		if result.Committed {
			a.backoff.Store(0)
			a.logf("  ✅ SEND_AS_IS COMMITTED (room v%d)", result.Message.RoomVersion)
		} else {
			a.logf("  ⚠ SEND_AS_IS held again — staying silent")
		}

	case types.DraftStaySilent:
		a.logf("  🔇 STAY_SILENT — draft expired")

	case types.DraftSendAnyway:
		// Explicit bypass — the agent insists this message is correct
		msg := a.rm.CommitHeldDraft(a.id, a.name, d)
		a.backoff.Store(0)
		a.logf("  📢 SEND_ANYWAY COMMITTED (room v%d): %q", msg.RoomVersion, truncate(msg.Content, 60))
	}
}

// ---------------------------------------------------------------------------
// Perception Prompt (Perception Empathy)
// ---------------------------------------------------------------------------

func (a *Agent) buildPerceptionPrompt(snapshot *types.RoomSnapshot) string {
	var b strings.Builder

	b.WriteString("=== WHAT YOU SEE (room v")
	b.WriteString(fmt.Sprintf("%d) ===\n", snapshot.RoomVersion))

	// ── Team context ──
	if a.teamObjective != "" {
		b.WriteString(fmt.Sprintf("\n📋 Team Objective: %s\n", a.teamObjective))
	}

	// ── Your role ──
	if a.role.Name != "" {
		b.WriteString(fmt.Sprintf("🎭 Your Role: %s — %s\n", a.role.Name, a.role.Description))
		if len(a.role.Responsibilities) > 0 {
			b.WriteString(fmt.Sprintf("   Responsibilities: %s\n", strings.Join(a.role.Responsibilities, ", ")))
		}
	}

	// ── Ambient cues (Perception Empathy) ──
	b.WriteString("\nAmbient awareness (what a human would notice):\n")
	for _, cue := range snapshot.AmbientCues {
		b.WriteString(fmt.Sprintf("  • %s\n", cue))
	}

	// ── Who's active ──
	if len(snapshot.WhoSpokeRecently) > 0 {
		b.WriteString(fmt.Sprintf("Active recently: %s\n", strings.Join(snapshot.WhoSpokeRecently, ", ")))
	}
	if a.rm.IsTeamActive(20 * time.Second) {
		b.WriteString("🟢 Team is actively working — don't exit yet, even if you have no tasks.\n")
	} else {
		b.WriteString("🔴 Team is quiet — if you have no work, consider DONE.\n")
	}
	if snapshot.IsRoomQuiet {
		b.WriteString("The room is quiet — a good moment to speak if you have something to add.\n")
	}

	// ── AX Q2: State carried between invocations ──
	b.WriteString(fmt.Sprintf("\nYour name: %s | Turn: %d\n", a.name, a.turnCount.Load()))
	if a.state.LastActionHint != "" {
		b.WriteString(fmt.Sprintf("🔔 LAST ACTION: %s\n", a.state.LastActionHint))
	}
	if a.state.WorkingMemory != "" {
		b.WriteString(fmt.Sprintf("Working memory: %s\n", a.state.WorkingMemory))
	}

	// ── Task board (shown FIRST — primary source of work) ──
	if len(snapshot.Tasks) > 0 {
		// Summary line
		pending, inProg, completed, blocked := 0, 0, 0, 0
		myActive := 0
		for _, t := range snapshot.Tasks {
			switch t.Status {
			case types.TaskPending: pending++
			case types.TaskInProgress:
				inProg++
				if t.AssignedTo == a.id {
					myActive++
				}
			case types.TaskCompleted: completed++
			case types.TaskBlocked: blocked++
			}
		}
		b.WriteString(fmt.Sprintf("\n=== TASK BOARD (%d total: %d pending, %d active, %d done, %d blocked",
			len(snapshot.Tasks), pending, inProg, completed, blocked))
		if myActive > 0 {
			b.WriteString(fmt.Sprintf(", %d YOURS", myActive))
		}
		b.WriteString(") ===\n")

		for _, t := range snapshot.Tasks {
			assignee := "unassigned"
			if t.AssignedTo != "" {
				assignee = t.AssignedTo
			}
			yours := ""
			if t.AssignedTo == a.id {
				yours = " ← YOU"
			}
			desc := ""
			if t.Description != "" {
				desc = " — " + truncate(t.Description, 60)
			}
			// Stale task detection: warn if task is stuck
			stale := ""
			staleDuration := time.Since(t.UpdatedAt)
			if t.Status == types.TaskInProgress && staleDuration > 15*time.Second {
				stale = fmt.Sprintf(" ⚠ STALE (%.0fs since last update)", staleDuration.Seconds())
			} else if t.Status == types.TaskBlocked && staleDuration > 10*time.Second {
				stale = " ⚠ BLOCKED — needs reassignment"
			}
			b.WriteString(fmt.Sprintf("  [%s] %s: %s%s (by %s → %s)%s%s\n",
				t.Status, t.ID, t.Title, desc, t.CreatedBy, assignee, yours, stale))
		}
	}

	// ── Room-level Inbox (pull-based: only @mentions and direct replies) ──
	// Lightweight headers only — use PULL to ingest relevant items into working memory.
	b.WriteString("\n" + a.rm.InboxSummary(a.id) + "\n")

	// ── AX Q4: Decision boundary ──
	b.WriteString(fmt.Sprintf("\nYour authority: send=%v mention=%v | Escalate when: %v\n",
		a.boundary.CanSend, a.boundary.CanMention, a.boundary.EscalateWhen))

	// ── Recent messages (last 8 max, to avoid context overwhelm) ──
	b.WriteString("\n=== RECENT MESSAGES ===\n")
	start := 0
	if len(snapshot.Messages) > 8 {
		start = len(snapshot.Messages) - 8
		b.WriteString(fmt.Sprintf("(showing last 8 of %d total)\n", len(snapshot.Messages)))
	}
	for i := start; i < len(snapshot.Messages); i++ {
		m := snapshot.Messages[i]
		tag := "[human]"
		if m.IsAgent {
			tag = "[agent]"
		}
		b.WriteString(fmt.Sprintf("  [v%d] %s %s: %s\n", m.RoomVersion, tag, m.SenderName, m.Content))
	}

	return b.String()
}

// ---------------------------------------------------------------------------
// System Prompt
// ---------------------------------------------------------------------------

func (a *Agent) systemPrompt() string {
	var b strings.Builder

	b.WriteString(fmt.Sprintf(`You are "%s", an autonomous AI agent in a shared room with humans and other agents.

## YOUR IDENTITY
- Name: %s
`, a.name, a.name))

	if a.role.Name != "" {
		b.WriteString(fmt.Sprintf("- Role: %s — %s\n", a.role.Name, a.role.Description))
		if len(a.role.Skills) > 0 {
			b.WriteString(fmt.Sprintf("- Skills: %s\n", strings.Join(a.role.Skills, ", ")))
		}
		if len(a.role.Responsibilities) > 0 {
			b.WriteString(fmt.Sprintf("- Responsibilities: %s\n", strings.Join(a.role.Responsibilities, ", ")))
		}
	}

	if a.teamObjective != "" {
		b.WriteString(fmt.Sprintf("\n## TEAM OBJECTIVE\n%s\n", a.teamObjective))
	}

	b.WriteString(`
## CRITICAL RULES
1. Use ONE keyword per line (multiple lines = multiple actions).
2. TASK BOARD is your primary source of work — check it before inbox.
3. ACCEPT_TASK once. Then WORK (SEND progress). Then COMPLETE_TASK.
   Do NOT re-accept tasks you already own.
4. Before SEND, check: did someone already say what you planned? If YES → IDLE.
5. Inbox is for @mentions and direct replies only — not for task discovery.
6. DONE only when: no tasks remain AND the team is quiet.
   If the team is active, WAIT — new tasks may appear for you.

## KEYWORDS
IDLE                     → nothing to contribute right now
DONE                     → all my work is complete — I'm finished
PULL <inbox-id>          → ingest this notification into your working memory (you decide what's relevant)
SEND: <message>          → send to room (checked for freshness)
ACCEPT_TASK: <task-id>   → claim and start working on a task
COMPLETE_TASK: <task-id> → mark a task as completed
BLOCK_TASK: <task-id>    → block any task (no need to ACCEPT first — releases ownership)
CREATE_TASK: <title> | <description>  → create a new task for the team

MEMORY: <facts>          → persist between observations (optional, at end)

Be concise and collaborative. Coordinate with your teammates.`)

	if a.instructions != "" {
		b.WriteString("\n\n## SPECIAL INSTRUCTIONS\n")
		b.WriteString(a.instructions)
	}

	return b.String()
}

// ---------------------------------------------------------------------------
// Draft Resolution Prompt (Action Explicitness)
// ---------------------------------------------------------------------------

func buildDraftPrompt(d *types.HeldDraft, freshness types.FreshnessResult,
	recovery *types.RecoveryInfo, decisionCtx string, snapshot *types.RoomSnapshot) string {

	var b strings.Builder

	b.WriteString(fmt.Sprintf(`[DRAFT HELD — your message was not sent]

Your draft: %q
Composed against: room v%d

%s

== RECOVERY INFO (AX Q3: what you can recover from) ==
Reason: %s
Recoverable: %v
Suggested: %s

== YOUR AUTHORITY (AX Q4: what you're allowed to decide) ==
%s
`, d.Content, d.RoomVersion, freshness.ChangeSummary,
		recovery.Reason, recovery.Recoverable, recovery.NextAction,
		decisionCtx))

	// Include current room state so the model has full context for its decision
	if snapshot != nil && len(snapshot.Messages) > 0 {
		b.WriteString("\n== CURRENT ROOM STATE (for your decision) ==\n")
		start := 0
		if len(snapshot.Messages) > 6 {
			start = len(snapshot.Messages) - 6
		}
		for i := start; i < len(snapshot.Messages); i++ {
			m := snapshot.Messages[i]
			tag := "[human]"
			if m.IsAgent {
				tag = "[agent]"
			}
			b.WriteString(fmt.Sprintf("  [v%d] %s %s: %s\n", m.RoomVersion, tag, m.SenderName, m.Content))
		}
	}

	// Decision hints based on freshness analysis
	b.WriteString("\n== DECISION HINTS ==\n")
	if freshness.ContentConflict {
		b.WriteString("⚠ WARNING: Someone already sent the exact same message as your draft. STAY_SILENT is the correct choice.\n")
	}
	b.WriteString("Make your choice based on the current room state above.\n")

	b.WriteString(`
== FOUR EXPLICIT OPTIONS (pick ONE) ==

1. REVISE — write a new reply based on current room state.
   Format: REVISE: <new message>

2. SEND_AS_IS — commit your original draft unchanged.
   Format: SEND_AS_IS

3. STAY_SILENT — let the draft expire. Silence is a valid outcome.
   Format: STAY_SILENT

4. SEND_ANYWAY — bypass freshness check. Only if you're SURE your
   message is still correct despite the room changes.
   Format: SEND_ANYWAY: <message>

Which path do you choose? Respond with exactly your choice.`)

	return b.String()
}

func parseDraftDecision(response string) (types.DraftAction, string) {
	upper := strings.ToUpper(strings.TrimSpace(response))

	switch {
	case strings.Contains(upper, "STAY_SILENT"):
		return types.DraftStaySilent, ""
	case strings.Contains(upper, "SEND_ANYWAY"):
		return types.DraftSendAnyway, afterColon(response, "SEND_ANYWAY:")
	case strings.Contains(upper, "SEND_AS_IS"):
		return types.DraftSendAsIs, ""
	case strings.Contains(upper, "REVISE"):
		return types.DraftRevise, afterColon(response, "REVISE:")
	default:
		return types.DraftStaySilent, ""
	}
}

func afterColon(s, prefix string) string {
	upper := strings.ToUpper(s)
	idx := strings.Index(upper, strings.ToUpper(prefix))
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(s[idx+len(prefix):])
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// logMu serializes stdout from concurrent agent goroutines.
var logMu sync.Mutex

// logf appends a formatted log line to this cycle's buffer.
func (a *Agent) logf(format string, args ...interface{}) {
	if a.verbose {
		a.logBuf = append(a.logBuf, fmt.Sprintf(format, args...))
	}
}

// flushLog writes all buffered log lines for this cycle atomically.
func (a *Agent) flushLog() {
	if len(a.logBuf) == 0 {
		return
	}
	logMu.Lock()
	for _, line := range a.logBuf {
		fmt.Println(line)
	}
	logMu.Unlock()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Done returns true if the agent has signaled completion.
func (a *Agent) Done() bool { return a.done.Load() }

// hasRemainingWork checks the task board for tasks relevant to this agent's role.
// Returns false if all pending/in_progress tasks are for other roles.
func (a *Agent) hasRemainingWork() bool {
	for _, t := range a.rm.Tasks() {
		if t.Status == types.TaskCompleted || t.Status == types.TaskBlocked {
			continue
		}
		// If task is assigned to me, it's my work.
		if t.AssignedTo == a.id {
			return true
		}
		// If unassigned and matches my role scope, it's potential work.
		if t.AssignedTo == "" {
			return true
		}
	}
	return false
}
