// Package room implements the shared workspace for general-purpose agent teams.
//
// Key properties:
//   - Monotonic version counter for freshness checks
//   - Room-level Inbox: notifications stored in the room, agents pull independently
//   - Perception Empathy surfaces: ambient cues, who's speaking, rhythm
//   - Task board: create, assign, update tasks; agents discover via inbox
//   - Decentralized: agents call Send() directly; room handles freshness internally
//   - Auto-detection: @mentions and replies create inbox entries automatically
//
// Human vs. Agent contrast (from the article):
//   Humans sense rhythm without reading every message — continuous perception.
//   Agents see snapshots — turn-based. AX bridges this gap.
package room

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agents-in-the-room/internal/types"
)

// atMentionRe matches @name patterns in messages.
var atMentionRe = regexp.MustCompile(`@(\w+)`)

// Room is a thread-safe shared workspace.
type Room struct {
	id            string
	name          string
	teamCfg       types.TeamConfig
	mu            sync.RWMutex
	messages      []types.Message
	version       atomic.Int64

	// Task board
	tasks     []types.Task
	taskIDSeq atomic.Int64

	// Room-level Inbox: notifications live in the room, agents pull independently.
	inbox      []types.InboxEntry
	inboxIDSeq atomic.Int64

	// Agent registry: agentID -> agentName (for @mention resolution)
	agentNames map[string]string

	// Ambient state for Perception Empathy
	lastMsgTime   time.Time
	activeSenders map[string]time.Time // sender -> last message time
}

// New creates a room. Version starts at 1.
func New(id, name string) *Room {
	return NewWithTeam(id, name, types.TeamConfig{Name: name})
}

// NewWithTeam creates a room with team configuration.
func NewWithTeam(id, name string, teamCfg types.TeamConfig) *Room {
	r := &Room{
		id:            id,
		name:          name,
		teamCfg:       teamCfg,
		activeSenders: make(map[string]time.Time),
		agentNames:    make(map[string]string),
	}
	r.version.Store(1)
	return r
}

// RegisterAgent adds an agent to the room's registry (for @mention resolution).
func (r *Room) RegisterAgent(agentID, agentName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.agentNames[agentID] = agentName
}

// TeamConfig returns the team configuration.
func (r *Room) TeamConfig() types.TeamConfig { return r.teamCfg }

// ID returns the room identifier.
func (r *Room) ID() string { return r.id }

// Version returns the current monotonic version.
func (r *Room) Version() int64 { return r.version.Load() }

// ---------------------------------------------------------------------------
// Decentralized Send — agents call this directly
// ---------------------------------------------------------------------------

// HumanSend commits a message from a human (bypasses freshness check).
func (r *Room) HumanSend(senderID, senderName, content string) types.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commitLocked(senderID, senderName, content, false)
}
// Performs freshness check internally. Returns the full result.
//
// If the room hasn't moved since draftVersion → commit.
// If the room moved → hold, return freshness info for agent to decide.
func (r *Room) Send(agentID, agentName, content string, draftVersion int64) *types.SendResult {
	r.mu.Lock()
	defer r.mu.Unlock()

	currentVersion := r.version.Load()

	// Case 1: Room hasn't moved → commit
	if currentVersion == draftVersion {
		msg := r.commitLocked(agentID, agentName, content, true)
		return &types.SendResult{Committed: true, Message: &msg}
	}

	// Case 2: Room moved → hold the draft
	var newMsgs []types.Message
	for i := len(r.messages) - 1; i >= 0; i-- {
		if r.messages[i].RoomVersion <= draftVersion {
			break
		}
		newMsgs = append([]types.Message{r.messages[i]}, newMsgs...)
	}

	// Detect content conflict: does any new message match the draft content?
	contentConflict := false
	for _, m := range newMsgs {
		if strings.TrimSpace(m.Content) == strings.TrimSpace(content) {
			contentConflict = true
			break
		}
	}

	summary := fmt.Sprintf("%d new message(s) since draft:", len(newMsgs))
	for _, m := range newMsgs {
		summary += fmt.Sprintf("\n  [%s]: %q", m.SenderName, truncate(m.Content, 60))
	}
	if contentConflict {
		summary += "\n⚠ CONTENT CONFLICT: someone already sent your exact message!"
	}

	held := &types.HeldDraft{
		ID:          fmt.Sprintf("held-%s-%d", agentID, time.Now().UnixNano()),
		AgentID:     agentID,
		Content:     content,
		RoomVersion: draftVersion,
		Attempts:    1,
	}

	return &types.SendResult{
		Committed: false,
		Held:      held,
		Freshness: types.FreshnessResult{
			IsStale:         true,
			RoomChanged:     newMsgs,
			ChangeSummary:   summary,
			ContentConflict: contentConflict,
		},
	}
}

// CommitHeldDraft commits a previously held draft, bypassing freshness check.
// Use only for SEND_ANYWAY. For REVISE and SEND_AS_IS, use Send() instead.
func (r *Room) CommitHeldDraft(agentID, agentName string, draft *types.HeldDraft) types.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commitLocked(agentID, agentName, draft.Content, true)
}

// SendHeldDraft sends a revised draft through the freshness check.
// Returns the same SendResult as Send(). Used for REVISE path.
func (r *Room) SendHeldDraft(agentID, agentName string, draft *types.HeldDraft) *types.SendResult {
	return r.Send(agentID, agentName, draft.Content, r.version.Load())
}

func (r *Room) commitLocked(senderID, senderName, content string, isAgent bool) types.Message {
	newVersion := r.version.Add(1)
	msg := types.Message{
		ID:          fmt.Sprintf("msg-%d-%d", newVersion, len(r.messages)),
		RoomID:      r.id,
		SenderID:    senderID,
		SenderName:  senderName,
		Content:     content,
		RoomVersion: newVersion,
		Timestamp:   time.Now(),
		IsAgent:     isAgent,
	}
	r.messages = append(r.messages, msg)
	r.lastMsgTime = msg.Timestamp
	r.activeSenders[senderName] = msg.Timestamp

	// Auto-detect @mentions and create inbox entries
	r.detectAndNotifyLocked(msg, senderID)

	return msg
}

// detectAndNotifyLocked scans a message for @mentions and creates inbox entries.
// Must be called with r.mu held.
func (r *Room) detectAndNotifyLocked(msg types.Message, senderID string) {
	// 1. @mention detection
	mentions := atMentionRe.FindAllStringSubmatch(msg.Content, -1)
	mentioned := make(map[string]bool)
	for _, m := range mentions {
		name := m[1]
		// Resolve name to agent ID
		for aid, aname := range r.agentNames {
			if aname == name && aid != senderID {
				mentioned[aid] = true
			}
		}
	}
	for aid := range mentioned {
		r.addInboxEntryLocked(types.NotifyMention, aid, msg.ID,
			fmt.Sprintf("@%s mentioned you: %q", msg.SenderName, truncate(msg.Content, 80)))
	}

	// 2. Reply detection: only when a human replies to an agent.
	// Agent-to-agent messages are normal room conversation, not attention signals.
	if len(r.messages) >= 2 {
		prev := r.messages[len(r.messages)-2]
		if prev.IsAgent && prev.SenderID != senderID && !msg.IsAgent {
			r.addInboxEntryLocked(types.NotifyReply, prev.SenderID, msg.ID,
				fmt.Sprintf("%s replied to you: %q", msg.SenderName, truncate(msg.Content, 80)))
		}
	}
}

// addInboxEntryLocked creates an inbox entry. Must be called with r.mu held.
func (r *Room) addInboxEntryLocked(notifyType types.NotifyType, targetID, messageID, summary string) string {
	id := fmt.Sprintf("inbox-%d", r.inboxIDSeq.Add(1))
	r.inbox = append(r.inbox, types.InboxEntry{
		ID:        id,
		Type:      notifyType,
		TargetID:  targetID,
		MessageID: messageID,
		Summary:   summary,
		CreatedAt: time.Now(),
		PulledBy:  make(map[string]bool),
	})
	return id
}

// ---------------------------------------------------------------------------
// Room-level Inbox
// ---------------------------------------------------------------------------

// AddInboxEntry pushes a notification into the room's inbox.
// If targetID is "", the notification is visible to all agents.
func (r *Room) AddInboxEntry(notifyType types.NotifyType, targetID, messageID, summary string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addInboxEntryLocked(notifyType, targetID, messageID, summary)
}

// UnpulledInbox returns inbox entries this agent hasn't pulled yet.
// The agent queries this when it has bandwidth.
func (r *Room) UnpulledInbox(agentID string) []types.InboxEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var entries []types.InboxEntry
	for _, e := range r.inbox {
		if !e.IsPulledBy(agentID) && (e.TargetID == "" || e.TargetID == agentID) {
			entries = append(entries, e)
		}
	}
	return entries
}

// PullInboxEntry marks an inbox entry as pulled by the agent.
// Returns the entry and whether it was found.
func (r *Room) PullInboxEntry(agentID, entryID string) (*types.InboxEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i := range r.inbox {
		if r.inbox[i].ID == entryID {
			r.inbox[i].Pull(agentID)
			e := r.inbox[i]
			return &e, true
		}
	}
	return nil, false
}

// InboxSummary returns lightweight headers of the agent's unpulled inbox.
// Following the AX principle: the agent decides what enters its context.
// Only type + ID + a minimal hint are shown — the agent must PULL to
// ingest the full content into its working memory.
func (r *Room) InboxSummary(agentID string) string {
	entries := r.UnpulledInbox(agentID)
	if len(entries) == 0 {
		return "Inbox: empty"
	}
	s := fmt.Sprintf("Inbox: %d unpulled item(s) — PULL the ones relevant to you", len(entries))
	for _, e := range entries {
		// Lightweight header only: type + ID + minimal hint. Not full content.
		// The agent must PULL to ingest the content into its context.
		s += fmt.Sprintf("\n  [%s] id=%s — hint: %s", e.Type, e.ID, truncate(e.Summary, 40))
	}
	return s
}

// InboxEntryDetail returns the full detail of an inbox entry (used after PULL).
func (r *Room) InboxEntryDetail(entryID string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.inbox {
		if e.ID == entryID {
			return fmt.Sprintf("[%s] %s", e.Type, e.Summary), true
		}
	}
	return "", false
}

// ---------------------------------------------------------------------------
// Perception Empathy — Snapshot
// ---------------------------------------------------------------------------

// Snapshot returns what the agent sees at this moment.
// This is the AX question 1 answer: "What does the agent see at the moment of action?"
//
// Perception Empathy: we surface not just raw messages, but what a human would
// naturally notice — who's active, is the room quiet, are people typing.
func (r *Room) Snapshot(agentID string) *types.RoomSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	msgs := make([]types.Message, len(r.messages))
	copy(msgs, r.messages)

	tasks := make([]types.Task, len(r.tasks))
	copy(tasks, r.tasks)

	// Compute ambient cues — what a human would sense without reading every message
	ambient := r.computeAmbientCues(agentID)

	// Who's been active recently?
	var active []string
	cutoff := time.Now().Add(-30 * time.Second)
	for name, t := range r.activeSenders {
		if t.After(cutoff) {
			active = append(active, name)
		}
	}

	return &types.RoomSnapshot{
		RoomID:           r.id,
		RoomVersion:      r.version.Load(),
		Messages:         msgs,
		LastMessageAt:    r.lastMsgTime,
		IsRoomQuiet:      time.Since(r.lastMsgTime) > 10*time.Second,
		WhoSpokeRecently: active,
		AmbientCues:      ambient,
		Tasks:            tasks,
	}
}

// computeAmbientCues generates human-like observations about room state.
// This is Perception Empathy in action: what would a human notice without trying?
func (r *Room) computeAmbientCues(agentID string) []string {
	var cues []string

	msgCount := len(r.messages)
	if msgCount == 0 {
		return []string{"The room is empty. No one has spoken yet."}
	}

	// Last speaker
	lastMsg := r.messages[msgCount-1]
	elapsed := time.Since(lastMsg.Timestamp)
	cues = append(cues, fmt.Sprintf("Last message was %.0fs ago by %s",
		elapsed.Seconds(), lastMsg.SenderName))

	// Conversation pace
	if msgCount >= 3 {
		t1 := r.messages[msgCount-1].Timestamp
		t3 := r.messages[max(0, msgCount-3)].Timestamp
		avgInterval := t1.Sub(t3) / 2
		if avgInterval < 5*time.Second {
			cues = append(cues, "Conversation is moving fast — many participants active")
		} else if avgInterval > 30*time.Second {
			cues = append(cues, "Conversation is slow; you have time to think")
		}
	}

	// Consensus check: are multiple agents converging?
	recentSenders := make(map[string]int)
	for i := max(0, msgCount-5); i < msgCount; i++ {
		if r.messages[i].IsAgent {
			recentSenders[r.messages[i].SenderName]++
		}
	}
	if len(recentSenders) >= 2 {
		cues = append(cues, fmt.Sprintf("%d agents are actively participating", len(recentSenders)))
	}

	// Duopoly detection: same 2 agents dominating?
	if msgCount >= 5 && len(recentSenders) == 2 {
		var names []string
		for n := range recentSenders {
			names = append(names, n)
		}
		cues = append(cues, fmt.Sprintf("⚠ Only %s and %s are speaking — someone new should jump in", names[0], names[1]))
	}

	return cues
}

// ---------------------------------------------------------------------------
// ---------------------------------------------------------------------------
// Task Board (general-purpose agent team)
// ---------------------------------------------------------------------------

// CreateTask adds a task to the room's task board.
// Deduplication: if a task with the same title already exists, returns the existing one.
func (r *Room) CreateTask(title, description, assignedTo, createdBy string) types.Task {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Dedup: same title (case-insensitive) → return existing task
	titleLower := strings.ToLower(strings.TrimSpace(title))
	for _, t := range r.tasks {
		if strings.ToLower(strings.TrimSpace(t.Title)) == titleLower {
			return t
		}
	}

	task := types.Task{
		ID:          fmt.Sprintf("task-%d", r.taskIDSeq.Add(1)),
		Title:       title,
		Description: description,
		AssignedTo:  assignedTo,
		Status:      types.TaskPending,
		CreatedBy:   createdBy,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	r.tasks = append(r.tasks, task)

	// Notify assigned agent (only — unassigned tasks are visible on the task board)
	if assignedTo != "" {
		r.addInboxEntryLocked(types.NotifyTaskAssigned, assignedTo, task.ID,
			fmt.Sprintf("Task assigned: %q — %s", title, truncate(description, 60)))
	}
	// No room_update for unassigned tasks — the TASK BOARD is the source of truth.

	return task
}

// Tasks returns a copy of the task board.
func (r *Room) Tasks() []types.Task {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cp := make([]types.Task, len(r.tasks))
	copy(cp, r.tasks)
	return cp
}

// UpdateTask changes a task's status and/or assignment.
func (r *Room) UpdateTask(update types.TaskUpdate) (*types.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i := range r.tasks {
		if r.tasks[i].ID == update.TaskID {
			r.tasks[i].Status = update.NewStatus
			r.tasks[i].UpdatedAt = time.Now()
			if update.AssignedTo != nil {
				r.tasks[i].AssignedTo = *update.AssignedTo
			}
			if update.NewStatus == types.TaskCompleted {
				now := time.Now()
				r.tasks[i].CompletedAt = &now
			}
			return &r.tasks[i], nil
		}
	}
	return nil, fmt.Errorf("task %q not found", update.TaskID)
}

// ---------------------------------------------------------------------------
// Human-readable timeline (continuous perception for humans)
// ---------------------------------------------------------------------------

// Timeline returns the message history in a human-friendly format.
func (r *Room) Timeline() []types.Message {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cp := make([]types.Message, len(r.messages))
	copy(cp, r.messages)
	return cp
}

// IsTeamActive returns true if any agent sent a message recently.
// Used by agents to decide whether to self-terminate: if the team is still
// working, an agent with no tasks should wait rather than exit.
func (r *Room) IsTeamActive(window time.Duration) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.messages) == 0 {
		return false
	}
	lastMsg := r.messages[len(r.messages)-1]
	return time.Since(lastMsg.Timestamp) < window
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func max(a, b int) int {
	if a > b {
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
