// Package types defines the core data types shared across the agent collaboration system.
//
// Implements the concepts from "Is Having Agents in the Room Meant to Be Chaotic?":
//   - Room-level Inbox (not per-agent): notifications stored in the room, agents pull at will
//   - Perception Empathy: surfacing what agents actually see vs. what they miss
//   - Action Explicitness: four explicit resolution paths for held drafts
//   - AX four questions answered per interface
//   - Human continuous perception contrast: agents operate on snapshots
//
// General-purpose agent team primitives:
//   - TeamConfig: shared team objective, rules, context
//   - AgentRole: per-agent role definition with skills & responsibilities
//   - Task: unit of work with assignment, status, and lifecycle
package types

import "time"

// ---------------------------------------------------------------------------
// Room — the shared workspace
// ---------------------------------------------------------------------------

// Message carries a RoomVersion marker for freshness checks.
type Message struct {
	ID          string
	RoomID      string
	SenderID    string
	SenderName  string
	Content     string
	RoomVersion int64 // monotonic version when this message was committed
	Timestamp   time.Time
	IsAgent     bool
}

// ---------------------------------------------------------------------------
// Room-level Inbox (pull-based, one per room)
// ---------------------------------------------------------------------------

// NotifyType categorizes attention-worthy events.
type NotifyType string

const (
	NotifyMention      NotifyType = "mention"       // @agent
	NotifyReply        NotifyType = "reply"         // reply to agent's message
	NotifyRoomUpdate   NotifyType = "room_update"   // relevant topic change
	NotifyTaskAssigned NotifyType = "task_assigned"
)

// InboxEntry is a queryable notification in the room's inbox.
// Multiple agents may pull the same entry independently.
type InboxEntry struct {
	ID         string
	Type       NotifyType
	TargetID   string   // which agent(s) this is for ("" = all)
	MessageID  string   // triggering message
	Summary    string   // one-line summary for quick scanning
	CreatedAt  time.Time
	PulledBy   map[string]bool // agents that have pulled this entry
}

// IsPulledBy returns whether the given agent has pulled this entry.
func (e *InboxEntry) IsPulledBy(agentID string) bool { return e.PulledBy[agentID] }

// Pull marks this entry as pulled by the given agent.
func (e *InboxEntry) Pull(agentID string) { e.PulledBy[agentID] = true }

// ---------------------------------------------------------------------------
// Room Snapshot — "what the agent sees at the moment of action"
// ---------------------------------------------------------------------------

// RoomSnapshot is the agent's view at the moment of observation.
// This is the answer to AX question 1: "What does the agent see at the moment of action?"
//
// Perception Empathy principle: the snapshot surfaces not just raw data,
// but what a human would notice without trying — rhythm, recency, relevance.
type RoomSnapshot struct {
	RoomID      string
	RoomVersion int64
	Messages    []Message     // full message log (may be large)
	Tasks       []Task        // current task board state

	// Perception Empathy hints — what a human would naturally sense:
	LastMessageAt    time.Time     // when was the last message? (rhythm)
	IsRoomQuiet      bool          // is the conversation dying down?
	WhoSpokeRecently []string      // which humans/agents are active?
	AmbientCues      []string      // things a human notices: "3 people typing", "consensus forming"
}

// ---------------------------------------------------------------------------
// Agent State — AX question 2: "What state does it carry between invocations?"
// ---------------------------------------------------------------------------

// AgentState persists between invocations. Answer to AX question 2.
type AgentState struct {
	AgentID         string
	Name            string
	WorkingMemory   string    // intermediate reasoning / scratchpad
	LastSeenAt      time.Time
	LastSeenVersion int64     // room version the agent last observed
	PullCursor      string    // last inbox entry ID the agent has seen
	BackoffLevel    int       // increases when drafts get held, resets on commit
	LastActionHint  string    // surfaced in observation to guide next action (AX Q2 cross-turn continuity)
}

// ---------------------------------------------------------------------------
// Recovery Surface — AX question 3: "What can it recover from?"
// ---------------------------------------------------------------------------

// RecoveryInfo describes what went wrong and how the agent can recover.
// Explicitly surfaced to the agent — not hidden in logs.
type RecoveryInfo struct {
	Reason      string // what happened: "draft held by freshness check", "send timeout"
	Recoverable bool   // can the agent continue?
	NextAction  string // suggested next step: "revise", "retry", "abort"
	HelpContext string // additional info the agent needs to recover
}

// ---------------------------------------------------------------------------
// Decision Boundary — AX question 4: "What is it allowed to decide?"
// ---------------------------------------------------------------------------

// DecisionBoundary defines what the agent is and isn't allowed to decide.
type DecisionBoundary struct {
	CanSend       bool     // can it send messages to the room?
	CanMention    bool     // can it @mention humans?
	CanCreateTask bool     // can it create tasks/subtasks?
	EscalateWhen  []string // conditions that require human escalation
	AutonomousMax int      // max autonomous actions before needing confirmation
}

// ---------------------------------------------------------------------------
// Held Draft + Freshness Check
// ---------------------------------------------------------------------------

// DraftAction is one of the four explicit paths after freshness check failure.
// Action Explicitness: these are surfaced to the agent as explicit options.
type DraftAction string

const (
	DraftRevise     DraftAction = "revise"      // rewrite against current room state
	DraftSendAsIs   DraftAction = "send_as_is"  // commit original; check again on send
	DraftStaySilent DraftAction = "stay_silent" // let draft expire; silence is a valid outcome
	DraftSendAnyway DraftAction = "send_anyway" // informed override: agent insists this is correct
)

// HeldDraft carries a room version marker for freshness comparison.
type HeldDraft struct {
	ID          string
	AgentID     string
	Content     string
	RoomVersion int64 // room version the draft was composed against
	Attempts    int   // how many times the freshness check has held it
}

// FreshnessResult is returned when the room compares draft version against current state.
type FreshnessResult struct {
	IsStale         bool
	RoomChanged     []Message // messages that arrived during composition
	ChangeSummary   string    // human-readable summary
	ContentConflict bool      // true if any new message has the same content as the draft
}

// DraftResolution is the agent's decision after a held draft.
type DraftResolution struct {
	Action DraftAction
	Draft  *HeldDraft
}

// ---------------------------------------------------------------------------
// Team & Role Configuration (general-purpose agent team)
// ---------------------------------------------------------------------------

// TeamConfig holds shared configuration for an agent team.
type TeamConfig struct {
	Name      string   // team name (e.g., "engineering", "support")
	Objective string   // what the team is working on
	Rules     []string // team conventions / constraints (e.g., "one person speaks at a time")
}

// AgentRole defines an agent's identity, skills, and responsibilities.
type AgentRole struct {
	Name             string   // role name (e.g., "Code Reviewer", "Analyst")
	Description      string   // brief description of the role
	Skills           []string // what the agent is good at
	Responsibilities []string // what the agent is responsible for
}

// ---------------------------------------------------------------------------
// Task Management (general-purpose agent team)
// ---------------------------------------------------------------------------

// TaskStatus represents the lifecycle of a task.
type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskInProgress TaskStatus = "in_progress"
	TaskCompleted  TaskStatus = "completed"
	TaskBlocked    TaskStatus = "blocked"
)

// Task is a unit of work in the team.
type Task struct {
	ID          string
	Title       string
	Description string
	AssignedTo  string     // agent ID (empty = unassigned)
	Status      TaskStatus
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time  // last status/assignment change
	CompletedAt *time.Time
}

// TaskUpdate represents a request to change a task's state.
type TaskUpdate struct {
	TaskID     string
	NewStatus  TaskStatus
	AssignedTo *string // nil=don't change, &""=release, &"id"=reassign
	Comment    string   // reason for the update
}

// ---------------------------------------------------------------------------
// SendResult — what the agent gets back after trying to send
// ---------------------------------------------------------------------------

// SendResult encapsulates all possible outcomes of a Send attempt.
type SendResult struct {
	Committed   bool            // did the message reach the room?
	Message     *Message        // the committed message (if successful)
	Held        *HeldDraft      // the held draft (if stale)
	Freshness   FreshnessResult // what changed (if stale)
	Recovery    *RecoveryInfo   // recovery surface (if error)
}
