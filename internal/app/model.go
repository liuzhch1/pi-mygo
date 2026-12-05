package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/liuzhch1/pi-mygo/internal/pi"
)

const (
	visibleSessions         = 5
	pageSize                = 50
	maxChats                = 8
	maxLiveClients          = 3
	chatCacheTTL            = 10 * time.Minute
	clientIdleTTL           = 10 * time.Minute
	draftSaveDelay          = 400 * time.Millisecond
	chatMinHeight   float32 = 260
	terminalMinSize float32 = 200
	terminalMaxSize float32 = 480
)

type persistedState struct {
	Projects         []Project               `json:"projects"`
	RemovedProjects  []string                `json:"removedProjects,omitempty"`
	Sessions         map[string][]pi.Session `json:"sessions"`
	ExpandedProjects []string                `json:"expandedProjects"`
	ArchivedSessions []string                `json:"archivedSessions"`
	ActiveProject    string                  `json:"activeProject"`
	ActiveSession    string                  `json:"activeSession"`
	SidebarWidth     float32                 `json:"sidebarWidth"`
	ChatShare        float32                 `json:"chatShare,omitempty"`
	InputDrafts      []persistedInputDraft   `json:"inputDrafts,omitempty"`
}

type persistedInputDraft struct {
	ProjectPath string     `json:"projectPath"`
	SessionPath string     `json:"sessionPath,omitempty"`
	Text        string     `json:"text"`
	Images      []pi.Image `json:"images,omitempty"`
	// Pending holds the messages queued for the chat's next turn.
	Pending []queuedMessage `json:"pending,omitempty"`
}

type Project = pi.Project

// queuedMessage is a message waiting for a turn: pi holds it while it runs, or
// the app keeps it for the next turn.
type queuedMessage struct {
	Text     string     `json:"text"`
	Behavior string     `json:"behavior"` // "steer" or "followUp"
	Images   []pi.Image `json:"images,omitempty"`
}

type terminalState struct {
	id         string
	number     int
	term       *terminal.Terminal
	opts       terminal.Options
	title      string
	error      string
	exited     bool
	closed     bool  // the tab is gone; late callbacks are ignored
	generation int64 // the start the callbacks belong to
}

type chatState struct {
	ID          string
	Path        string
	ProjectPath string

	Messages         []pi.Message
	ToolRuns         map[string]pi.ToolRun
	Collapsed        map[string]bool
	ExpandedBlocks   map[string]bool
	Running          bool
	Loading          bool // the chat is reading its history
	Starting         bool // pi has the turn but has not streamed it yet
	Status           string
	Error            string
	LiveID           string
	VisibleCount     int
	BranchTree       []*pi.BranchNode
	BranchLeafID     string
	BranchBusy       bool
	BranchError      string
	InputDraft       string
	Images           []pi.Image
	imageSources     []ui.ImageSource
	attachmentScroll ui.ScrollState
	pickingImages    bool
	queueImages      []queuedMessage
	Queue            pi.Queue
	// Pending is what the app keeps for the chat's next turn: a queue restored
	// from the last launch, or what pi held when it went away.
	Pending []queuedMessage
	// queueScroll follows the newest queued message as the list grows.
	queueScroll ui.ScrollState
	// terminals are the shell tabs of this chat, with terminalTab the one
	// showing.
	terminals      []*terminalState
	terminalTab    int
	terminalSeq    int
	terminalScroll ui.ScrollState
	terminalMaxX   float32
	terminalFollow bool
	terminalLabel  string
	terminalOpen   bool
	// draftCaretEnd puts the caret after the text the app puts in the composer.
	draftCaretEnd bool

	client          *pi.Client
	clientReady     chan struct{}
	clientErr       error
	generation      int64
	loadToken       int64
	stopRequested   atomic.Bool // a turn still handed to pi stops before its prompt
	lastUsed        time.Time
	loaded          bool
	loadedAt        time.Time
	mtimeMS         float64
	size            int64
	pendingUserID   string
	pendingSteers   []pi.Message
	liveAssistantID string
	openMessageID   string
	modelKey        string
	modelChosen     bool
	thinkingLevel   string
	thinkingLevels  []string
	thinkingChosen  bool
	list            ui.ListState
}

func newChat(id, projectPath, path string) *chatState {
	return &chatState{
		ID: id, ProjectPath: projectPath, Path: path,
		ToolRuns: map[string]pi.ToolRun{}, Collapsed: map[string]bool{}, ExpandedBlocks: map[string]bool{},
		VisibleCount: pageSize,
	}
}

type itemKind int

const (
	itemUser itemKind = iota
	itemTurn
	itemNote
)

type displayItem struct {
	ID       string
	Kind     itemKind
	Key      string
	Messages []pi.Message
}

type messageEdit struct {
	ChatID    string
	MessageID string
	Draft     string
	Saving    bool
}

type App struct {
	Window    *mygo.Window
	StorePath string
	app       *app
}

func New() *App { return &App{app: newApp()} }

func (a *App) Boot() {
	if a.StorePath == "" {
		home, _ := os.UserHomeDir()
		a.StorePath = filepath.Join(home, ".pi", "pi-mygo", "state.json")
	}
	a.app.storePath = a.StorePath
	a.app.win = a.Window
	a.update(func() { a.app.loadPersisted() })
	a.app.loadModels(false)
}

func (a *App) Close()                { a.app.close() }
func (a *App) LoadModels(force bool) { a.app.loadModels(force) }
func (a *App) RefreshGitBranch()     { a.app.refreshGitBranch() }
func (a *App) View(c *ui.Context)    { a.app.View(c) }

// StartMaintenance evicts idle clients until the application closes.
func (a *App) StartMaintenance(ctx context.Context) {
	ctx, a.app.maintenanceCancel = context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.update(a.app.evictClients)
			case <-ctx.Done():
				return
			}
		}
	}()
}

func (a *App) update(fn func()) {
	if a.Window != nil {
		a.Window.Update(fn)
	} else {
		fn()
	}
}

type app struct {
	win *mygo.Window

	storePath         string
	projects          []Project
	removedProjects   map[string]bool
	sessions          map[string][]pi.Session
	expandedProjects  map[string]bool
	archivedSessions  map[string]bool
	showAllSessions   map[string]bool
	activeProject     string
	activeSession     string
	draftChatID       string
	booted            bool
	sidebarOpen       bool
	sidebarWidth      float32
	chatShare         float32
	sidebarAutoHidden bool
	windowWasNarrow   bool

	draftFocus      ui.Handle
	models          []pi.Model
	modelsLoaded    bool
	defaultModel    *pi.Model
	defaultThinking string
	modelKey        string
	modelChosen     bool
	thinkingLevel   string
	thinkingLevels  []string
	thinkingChosen  bool
	gitBranch       string
	catalogIssue    string
	appError        string
	copiedMessageID string
	copiedAt        time.Time
	addOpen         bool
	addPath         string
	addError        string
	picking         bool
	edit            *messageEdit
	modelOpen       bool
	thinkingOpen    bool
	branchesOpen    bool
	forkingTurnID   string
	imagePreview    *imagePreview
	terminalFocus   string
	terminalSplit   ui.Handle

	chats             map[string]*chatState
	blankChat         *chatState
	sequence          atomic.Int64
	md                markdown.Options
	mdTheme           *markdown.Theme
	closed            bool
	jobs              map[string]bool
	persistMu         sync.Mutex
	persistRevision   uint64
	persistWG         sync.WaitGroup
	draftPersistTimer *time.Timer
	maintenanceCancel context.CancelFunc
}

type imagePreview struct {
	open   bool
	source ui.ImageSource
}

func newApp() *app {
	return &app{
		projects: []Project{}, removedProjects: map[string]bool{}, sessions: map[string][]pi.Session{},
		expandedProjects: map[string]bool{}, archivedSessions: map[string]bool{}, showAllSessions: map[string]bool{},
		sidebarOpen: true, sidebarWidth: 278, chats: map[string]*chatState{}, jobs: map[string]bool{},
		blankChat: newChat("", "", ""), chatShare: 70,
	}
}

func (a *app) newMessageID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixMilli(), a.sequence.Add(1))
}

func newChatID(projectPath string) string {
	return "new-chat:" + pi.CanonicalProjectPath(projectPath)
}

func (a *app) toggleTerminal() {
	chat := a.activeChat()
	if chat == nil || chat.ProjectPath == "" {
		return
	}
	chat.terminalOpen = !chat.terminalOpen
	if chat.terminalOpen {
		if state := a.showTerminal(chat); state != nil {
			a.terminalFocus = state.id
		}
	}
}

func (a *app) closeChatTerminals(chat *chatState) {
	if chat == nil {
		return
	}
	for _, state := range chat.terminals {
		state.closed = true
		if a.terminalFocus == state.id {
			a.terminalFocus = ""
		}
		if state.term != nil {
			state.term.Close()
		}
	}
	chat.terminals = nil
	chat.terminalTab = 0
	chat.terminalSeq = 0
	chat.terminalFollow = false
	chat.terminalMaxX = 0
	chat.terminalLabel = ""
	chat.terminalOpen = false
}

func (a *app) newTerminalTab(chat *chatState) *terminalState {
	if chat == nil || chat.ProjectPath == "" {
		return nil
	}
	chat.terminalSeq++
	state := &terminalState{
		id:     a.newMessageID("term"),
		number: chat.terminalSeq,
		opts: terminal.Options{
			Dir:              pi.CanonicalProjectPath(chat.ProjectPath),
			ShellIntegration: true,
			Padding:          terminal.Padding{X: 10, Y: 6},
		},
	}
	chat.terminals = append(chat.terminals, state)
	chat.terminalTab = len(chat.terminals) - 1
	a.startTerminal(state)
	chat.terminalFollow = true
	return state
}

func (a *app) startTerminal(state *terminalState) {
	state.closed = false
	state.generation++
	generation := state.generation
	opts := state.opts
	opts.OnTitle = func(title string) {
		a.update(func() {
			if state.generation == generation && !state.closed {
				state.title = pi.CleanTitle(title)
			}
		})
	}
	opts.OnExit = func(int) {
		a.update(func() {
			if state.generation == generation && !state.closed {
				state.exited = true
				state.title = "Shell exited"
			}
		})
	}
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if state.generation != generation || state.closed {
			return false
		}
		if mods == ui.Ctrl && key == ui.KeyBackquote {
			a.toggleTerminal()
			return true
		}
		return false
	}
	term, err := terminal.New(opts)
	if err != nil {
		state.error = err.Error()
		return
	}
	state.term, state.exited, state.title, state.error = term, false, "", ""
}

func (a *app) showTerminal(chat *chatState) *terminalState {
	if chat == nil || chat.ProjectPath == "" {
		return nil
	}
	if len(chat.terminals) == 0 {
		a.newTerminalTab(chat)
	}
	if chat.terminalTab < 0 || chat.terminalTab >= len(chat.terminals) {
		chat.terminalTab = len(chat.terminals) - 1
	}
	state := chat.terminals[chat.terminalTab]
	if state.term != nil || state.error != "" {
		return state
	}
	a.startTerminal(state)
	return state
}

func (a *app) restartTerminal(chat *chatState) {
	state := a.showTerminal(chat)
	if state == nil {
		return
	}
	if state.term != nil {
		state.term.Close()
		state.term = nil
	}
	state.error, state.exited, state.title = "", false, ""
	a.startTerminal(state)
}

func (a *app) closeTerminalTab(chat *chatState, index int) {
	if chat == nil || index < 0 || index >= len(chat.terminals) {
		return
	}
	state := chat.terminals[index]
	state.closed = true
	if a.terminalFocus == state.id {
		a.terminalFocus = ""
	}
	if state.term != nil {
		state.term.Close()
	}
	active := index == chat.terminalTab
	chat.terminals = append(chat.terminals[:index], chat.terminals[index+1:]...)
	if len(chat.terminals) == 0 {
		chat.terminalTab = 0
		chat.terminalSeq = 0
		chat.terminalFollow = false
		chat.terminalMaxX = 0
		chat.terminalLabel = ""
		chat.terminalOpen = false
		return
	}
	switch {
	case index < chat.terminalTab:
		chat.terminalTab--
	case chat.terminalTab >= len(chat.terminals):
		chat.terminalTab = len(chat.terminals) - 1
	}
	if active {
		a.terminalFocus = chat.terminals[chat.terminalTab].id
	}
}

func (a *app) closeTerminals() {
	for _, chat := range a.chats {
		a.closeChatTerminals(chat)
	}
	a.closeChatTerminals(a.blankChat)
	a.terminalFocus = ""
}

func (a *app) activeChat() *chatState {
	id := a.activeSession
	if id == "" {
		id = a.draftChatID
	}
	if id != "" {
		if chat := a.chats[id]; chat != nil {
			return chat
		}
	}
	return a.blankChat
}

func (a *app) ensureChat(id, projectPath, path string) *chatState {
	chat := a.chats[id]
	if chat == nil {
		chat = newChat(id, projectPath, path)
		a.chats[id] = chat
	}
	if projectPath != "" {
		chat.ProjectPath = projectPath
	}
	if path != "" {
		chat.Path = path
	}
	return chat
}

func (a *app) update(fn func()) {
	if a.closed || a.win == nil {
		return
	}
	a.win.Update(func() {
		if !a.closed {
			fn()
		}
	})
}

func (a *app) run(name string, fn func()) {
	if a.jobs[name] {
		return
	}
	a.jobs[name] = true
	go func() {
		defer func() {
			a.update(func() { delete(a.jobs, name) })
		}()
		fn()
	}()
}

func (a *app) loadPersisted() {
	data, err := os.ReadFile(a.storePath)
	if err == nil {
		var state persistedState
		if json.Unmarshal(data, &state) == nil {
			seen := map[string]bool{}
			for _, project := range state.Projects {
				project = pi.ProjectFromPath(project.Path)
				if !seen[project.Path] {
					seen[project.Path] = true
					a.projects = append(a.projects, project)
				}
			}
			a.sessions = state.Sessions
			if a.sessions == nil {
				a.sessions = map[string][]pi.Session{}
			}
			for _, path := range state.RemovedProjects {
				a.removedProjects[pi.CanonicalProjectPath(path)] = true
			}
			for _, path := range state.ExpandedProjects {
				a.expandedProjects[path] = true
			}
			for _, path := range state.ArchivedSessions {
				a.archivedSessions[path] = true
			}
			a.activeProject, a.activeSession = pi.CanonicalProjectPath(state.ActiveProject), state.ActiveSession
			if !seen[a.activeProject] {
				a.activeProject, a.activeSession = "", ""
			}
			if state.SidebarWidth >= sidebarMinWidth && state.SidebarWidth <= sidebarMaxWidth {
				a.sidebarWidth = state.SidebarWidth
			}
			if state.ChatShare > 0 && state.ChatShare <= 100 {
				a.chatShare = state.ChatShare
			}
			for _, draft := range state.InputDrafts {
				projectPath := pi.CanonicalProjectPath(draft.ProjectPath)
				if !seen[projectPath] || (draft.Text == "" && len(draft.Pending) == 0 && len(draft.Images) == 0) {
					continue
				}
				id, path := newChatID(projectPath), ""
				if draft.SessionPath != "" {
					id, path = draft.SessionPath, draft.SessionPath
				}
				chat := a.ensureChat(id, projectPath, path)
				chat.InputDraft, chat.Pending = draft.Text, draft.Pending
				chat.restoreImages(draft.Images)
				a.ensurePendingSteerBubbles(chat)
			}
			pi.SeedSessionCache(a.sessions)
		}
	}
	if len(a.expandedProjects) == 0 {
		for _, project := range a.projects {
			a.expandedProjects[project.Path] = true
		}
	}
	if a.activeProject != "" && a.activeSession != "" {
		a.openExistingSession(a.activeProject, a.activeSession, false)
	} else if a.activeProject != "" {
		a.newChat(a.activeProject)
	} else if len(a.projects) > 0 {
		a.newChat(a.projects[0].Path)
	}
	if chat := a.activeChat(); chat != a.blankChat && !chat.loaded && chat.Path != "" {
		a.loadChat(chat, false)
	}
	a.booted = true
	a.refreshAllProjects()
	a.discoverProjects()
}

func (a *app) persist() {
	state := persistedState{
		Projects: a.projects, RemovedProjects: mapKeys(a.removedProjects), Sessions: a.sessions,
		ActiveProject: a.activeProject, ActiveSession: a.activeSession, SidebarWidth: a.sidebarWidth,
		ChatShare:        a.chatShare,
		ExpandedProjects: mapKeys(a.expandedProjects), ArchivedSessions: mapKeys(a.archivedSessions),
	}
	for _, chat := range a.chats {
		if chat.ProjectPath == "" || (chat.InputDraft == "" && len(chat.Pending) == 0 && len(chat.Images) == 0) {
			continue
		}
		state.InputDrafts = append(state.InputDrafts, persistedInputDraft{
			ProjectPath: chat.ProjectPath, SessionPath: chat.Path, Text: chat.InputDraft, Images: chat.Images, Pending: chat.Pending,
		})
	}
	sort.Strings(state.RemovedProjects)
	sort.Strings(state.ExpandedProjects)
	sort.Strings(state.ArchivedSessions)
	sort.Slice(state.InputDrafts, func(i, j int) bool {
		if state.InputDrafts[i].ProjectPath != state.InputDrafts[j].ProjectPath {
			return state.InputDrafts[i].ProjectPath < state.InputDrafts[j].ProjectPath
		}
		return state.InputDrafts[i].SessionPath < state.InputDrafts[j].SessionPath
	})
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	a.persistMu.Lock()
	a.persistRevision++
	revision := a.persistRevision
	a.persistMu.Unlock()
	a.persistWG.Add(1)
	go func() {
		defer a.persistWG.Done()
		a.persistMu.Lock()
		defer a.persistMu.Unlock()
		// A newer snapshot supersedes writes that have not started yet.
		if revision != a.persistRevision {
			return
		}
		if err := os.MkdirAll(filepath.Dir(a.storePath), 0o700); err != nil {
			return
		}
		temporary := a.storePath + ".tmp"
		if os.WriteFile(temporary, data, 0o600) == nil {
			_ = os.Rename(temporary, a.storePath)
		}
	}()
}

func (a *app) scheduleDraftPersist() {
	if a.draftPersistTimer != nil {
		a.draftPersistTimer.Stop()
	}
	a.draftPersistTimer = time.AfterFunc(draftSaveDelay, func() {
		a.update(a.persist)
	})
}

func mapKeys(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for key, value := range values {
		if value {
			out = append(out, key)
		}
	}
	return out
}

func (a *app) discoverProjects() {
	go func() {
		discovered := pi.DiscoverProjects(12)
		a.update(func() {
			seen := make(map[string]bool, len(a.projects)+len(discovered))
			for _, project := range a.projects {
				seen[project.Path] = true
			}
			var added []Project
			for _, project := range discovered {
				if seen[project.Path] || a.removedProjects[project.Path] {
					continue
				}
				seen[project.Path] = true
				added = append(added, project)
			}
			if len(added) == 0 {
				return
			}
			a.projects = append(added, a.projects...)
			for _, project := range added {
				a.expandedProjects[project.Path] = true
			}
			a.refreshProjects(added)
			if a.activeProject == "" {
				a.newChat(a.projects[0].Path)
			} else {
				a.persist()
			}
		})
	}()
}

func (a *app) refreshAllProjects() {
	a.refreshProjects(a.projects)
}

func (a *app) refreshProjects(projects []Project) {
	projects = append([]Project(nil), projects...)
	go func() {
		result := pi.ScanAllProjects(projects)
		a.update(func() {
			for _, project := range projects {
				a.sessions[project.Path] = result[project.Path]
			}
			a.persist()
		})
	}()
}

func (a *app) refreshProject(path string) {
	go func() {
		sessions, _ := pi.ScanProjectSessions(path)
		a.update(func() {
			a.sessions[path] = sessions
			a.persist()
		})
	}()
}

func (a *app) adoptSessionPath(chat *chatState, path string) {
	if path == "" {
		return
	}
	oldID := chat.ID
	chat.Path = path
	if oldID != path {
		delete(a.chats, oldID)
		chat.ID = path
		a.chats[path] = chat
		if a.activeSession == oldID {
			a.activeSession = path
		}
		if a.draftChatID == oldID {
			a.draftChatID = ""
			a.activeSession = path
		}
	}
	if a.archivedSessions[path] {
		delete(a.archivedSessions, path)
	}
	if !containsSession(a.sessions[chat.ProjectPath], path) {
		title := "New chat"
		for _, message := range chat.Messages {
			if message.Role == "user" {
				title = pi.CleanTitle(messageText(message))
				break
			}
		}
		a.sessions[chat.ProjectPath] = append([]pi.Session{{Path: path, Title: title, Modified: time.Now().UnixMilli()}}, a.sessions[chat.ProjectPath]...)
	}
	a.persist()
}

func containsSession(sessions []pi.Session, path string) bool {
	for _, session := range sessions {
		if session.Path == path {
			return true
		}
	}
	return false
}

func (a *app) newChat(projectPath string) {
	if projectPath == "" && len(a.projects) > 0 {
		projectPath = a.projects[0].Path
	}
	projectPath = pi.CanonicalProjectPath(projectPath)
	a.discardEmptyDraft()
	a.activeProject = projectPath
	a.activeSession = ""
	id := newChatID(projectPath)
	chat := a.chats[id]
	fresh := chat == nil || !reusableNewChat(chat)
	if fresh {
		// A draft whose first prompt is being submitted or is already running
		// keeps its identity until pi assigns its session path. Use another one.
		if chat != nil {
			id = a.newMessageID("draft")
		}
		chat = newChat(id, projectPath, "")
		a.chats[id] = chat
	}
	a.draftChatID = id
	a.edit = nil
	a.draftFocus.Focus()
	if fresh {
		a.useCatalogDefaults(chat)
	} else {
		chat.lastUsed = time.Now()
		a.restoreChatSelection(chat)
	}
	a.refreshGitBranch()
	a.persist()
}

func reusableNewChat(chat *chatState) bool {
	return chat.Path == "" && len(chat.Messages) == 0 && !chat.Running && !chat.Loading
}

// useCatalogDefaults starts a draft with pi's default model and thinking level.
// A session model is restored only when opening that session again.
func (a *app) useCatalogDefaults(chat *chatState) {
	modelKey := ""
	modelChosen := a.modelChosen && a.findModel(a.modelKey) != nil
	if modelChosen {
		modelKey = a.modelKey
	} else if a.defaultModel != nil && a.defaultModel.Usable() {
		modelKey = a.defaultModel.Key()
	} else if a.findModel(a.modelKey) != nil {
		modelKey = a.modelKey
	} else if len(a.models) > 0 {
		modelKey = a.models[0].Key()
	}
	thinkingLevel := a.defaultThinking
	model := a.findModel(modelKey)
	if !pi.ValidThinkingLevel(thinkingLevel) || len(pi.SupportedThinkingLevels(model)) == 0 {
		thinkingLevel = "off"
	}
	chat.modelKey, chat.modelChosen = modelKey, modelChosen
	chat.thinkingLevel = pi.ClampThinkingLevel(model, thinkingLevel)
	chat.thinkingLevels = pi.SupportedThinkingLevels(model)
	chat.thinkingChosen = false
	a.modelKey, a.modelChosen = chat.modelKey, chat.modelChosen
	a.thinkingLevel, a.thinkingLevels, a.thinkingChosen = chat.thinkingLevel, chat.thinkingLevels, chat.thinkingChosen
}

func (a *app) restoreChatSelection(chat *chatState) {
	a.modelKey, a.modelChosen = chat.modelKey, chat.modelChosen
	a.thinkingLevel, a.thinkingLevels, a.thinkingChosen = chat.thinkingLevel, chat.thinkingLevels, chat.thinkingChosen
	if a.findModel(a.modelKey) == nil {
		a.useCatalogDefaults(chat)
	}
}

func (a *app) discardEmptyDraft() {
	if a.draftChatID == "" {
		return
	}
	chat := a.chats[a.draftChatID]
	if chat != nil && reusableNewChat(chat) && chat.client == nil && chat.clientReady == nil && chat.InputDraft == "" && len(chat.Images) == 0 {
		a.closeChatTerminals(chat)
		delete(a.chats, chat.ID)
	}
	a.draftChatID = ""
}

func (a *app) openExistingSession(projectPath, path string, refresh bool) {
	a.discardEmptyDraft()
	chat := a.ensureChat(path, projectPath, path)
	a.activeProject, a.activeSession, a.draftChatID = projectPath, path, ""
	chat.lastUsed = time.Now()
	a.edit = nil
	a.restoreChatSelection(chat)
	if !chat.loaded {
		a.loadChat(chat, false)
	} else if refresh {
		a.revalidateChat(chat)
	}
	a.expandedProjects[projectPath] = true
	a.refreshGitBranch()
	a.persist()
}

func (a *app) revalidateChat(chat *chatState) {
	if chat.Path == "" || chat.client != nil || chat.clientReady != nil || chat.Running {
		return
	}
	path := chat.Path
	go func() {
		info, err := os.Stat(path)
		a.update(func() {
			if err == nil && chat.client == nil && chat.clientReady == nil && !chat.Running &&
				(time.Since(chat.loadedAt) > chatCacheTTL || float64(info.ModTime().UnixNano())/1e6 != chat.mtimeMS || info.Size() != chat.size) {
				a.loadChat(chat, true)
			}
		})
	}()
}

func (a *app) loadChat(chat *chatState, background bool) {
	if chat.Path == "" || chat.client != nil || chat.clientReady != nil {
		return
	}
	chat.loadToken++
	token := chat.loadToken
	if !background || len(chat.Messages) == 0 {
		chat.Loading = true
	}
	path := chat.Path
	go func() {
		history, err := pi.LoadSessionHistory(path)
		if err != nil {
			a.update(func() {
				if token == chat.loadToken {
					a.loadHistoryFromPi(chat, token)
				}
			})
			return
		}
		a.update(func() {
			if token != chat.loadToken {
				return
			}
			firstLoad := !chat.loaded
			a.applyHistory(chat, history.Messages, history.Tree, history.LeafID)
			chat.Loading = false
			chat.mtimeMS, chat.size = history.MtimeMS, history.Size
			if firstLoad {
				chat.VisibleCount = pageSize
			}
			if chat.modelKey == "" && history.Model != nil && history.Model.Usable() {
				chat.modelKey = history.Model.Key()
				if chat == a.activeChat() {
					a.modelKey = chat.modelKey
				}
			}
			if chat.thinkingLevel == "" && history.ThinkingLevel != "" {
				chat.thinkingLevel = history.ThinkingLevel
				if chat == a.activeChat() {
					a.thinkingLevel = chat.thinkingLevel
				}
			}
			if len(chat.thinkingLevels) == 0 {
				model := a.findModel(chat.modelKey)
				chat.thinkingLevels = pi.SupportedThinkingLevels(model)
				if chat == a.activeChat() {
					a.thinkingLevels = chat.thinkingLevels
				}
			}
			a.trimChatStates()
		})
	}()
}

func (a *app) applyHistory(chat *chatState, messages []pi.Message, tree []*pi.TreeNode, leaf string) {
	chat.Messages = messages
	chat.ToolRuns = map[string]pi.ToolRun{}
	for _, message := range messages {
		if message.Role != "toolResult" || message.ToolCallID == "" {
			continue
		}
		run := chat.ToolRuns[message.ToolCallID]
		run.Result, run.IsError = messageText(message), message.IsError
		chat.ToolRuns[message.ToolCallID] = run
	}
	chat.Collapsed = collapsedTurns(messages)
	chat.ExpandedBlocks = map[string]bool{}
	chat.BranchTree = pi.ProjectBranchTree(tree)
	chat.BranchLeafID = leaf
	chat.BranchBusy, chat.BranchError = false, ""
	chat.loaded, chat.loadedAt = true, time.Now()
	a.restoreSteerBubbles(chat)
}

func (a *app) loadHistoryFromPi(chat *chatState, token int64) {
	go func() {
		client, err := a.ensureClient(chat)
		if err != nil {
			a.update(func() {
				if token == chat.loadToken {
					chat.Error, chat.Loading = err.Error(), false
				}
			})
			return
		}
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		context, err := readChatContext(ctx, client)
		a.update(func() {
			if token != chat.loadToken {
				return
			}
			if err != nil {
				chat.Error, chat.Loading = err.Error(), false
				return
			}
			a.applyClientState(chat, context.state)
			a.applyHistory(chat, context.messages, context.tree, context.leaf)
			chat.Loading = false
		})
	}()
}

func (a *app) trimChatStates() {
	var loaded []*chatState
	for _, chat := range a.chats {
		if len(chat.Messages) > 0 {
			loaded = append(loaded, chat)
		}
	}
	if len(loaded) <= maxChats {
		return
	}
	sort.Slice(loaded, func(i, j int) bool { return loaded[i].lastUsed.Before(loaded[j].lastUsed) })
	excess := len(loaded) - maxChats
	for _, chat := range loaded {
		if excess <= 0 {
			break
		}
		if chat == a.activeChat() || chat.Running || chat.client != nil || chat.clientReady != nil {
			continue
		}
		chat.loaded = false
		chat.Messages = nil
		chat.ToolRuns = map[string]pi.ToolRun{}
		chat.Collapsed, chat.ExpandedBlocks = map[string]bool{}, map[string]bool{}
		chat.VisibleCount = pageSize
		chat.Error, chat.Status, chat.LiveID = "", "", ""
		chat.BranchTree, chat.BranchLeafID = nil, ""
		chat.list = ui.ListState{}
		excess--
	}
}

func (a *app) refreshGitBranch() {
	path := a.activeProject
	go func() {
		branch := pi.ReadGitBranch(path)
		a.update(func() {
			if a.activeProject == path {
				a.gitBranch = branch
			}
		})
	}()
}

func (a *app) loadModels(force bool) {
	if a.jobs["catalog"] || (a.modelsLoaded && !force) {
		return
	}
	a.run("catalog", func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		home, _ := os.UserHomeDir()
		catalog, err := pi.LoadCatalog(ctx, home)
		a.update(func() {
			if err != nil {
				a.catalogIssue = err.Error()
				return
			}
			a.catalogIssue = ""
			a.models, a.modelsLoaded = catalog.Models, true
			a.defaultModel = catalog.DefaultModel
			if catalog.DefaultModel != nil {
				a.defaultThinking = catalog.ThinkingLevel
				if !pi.ValidThinkingLevel(a.defaultThinking) {
					a.defaultThinking = "off"
				}
			}
			chat := a.activeChat()
			if chat != a.blankChat {
				if chat.Path == "" {
					a.useCatalogDefaults(chat)
				} else if a.findModel(chat.modelKey) == nil {
					a.restoreChatSelection(chat)
				}
			}
		})
	})
}

func (a *app) findModel(key string) *pi.Model {
	for _, model := range a.models {
		if model.Key() == key || (key != "" && model.ID == key[strings.Index(key, "/")+1:]) {
			copy := model
			return &copy
		}
	}
	return nil
}

func (a *app) applyClientState(chat *chatState, state pi.SessionState) {
	if state.Model != nil && state.Model.Usable() {
		found := false
		for _, model := range a.models {
			if model.Key() == state.Model.Key() {
				found = true
				break
			}
		}
		if !found {
			a.models = append(a.models, *state.Model)
		}
		chat.modelKey = state.Model.Key()
		if chat == a.activeChat() {
			a.modelKey = chat.modelKey
		}
	}
	if pi.ValidThinkingLevel(state.ThinkingLevel) {
		chat.thinkingLevel = state.ThinkingLevel
		if chat == a.activeChat() {
			a.thinkingLevel = chat.thinkingLevel
		}
	}
}

func (a *app) close() {
	if a.closed {
		return
	}
	a.closed = true
	if a.draftPersistTimer != nil {
		a.draftPersistTimer.Stop()
	}
	// What pi still holds moves into each chat's pending list, which is what
	// the next launch reads back.
	for _, chat := range a.chats {
		a.adoptQueue(chat)
	}
	if a.storePath != "" {
		a.persist()
		a.persistWG.Wait()
	}
	if a.maintenanceCancel != nil {
		a.maintenanceCancel()
	}
	for _, chat := range a.chats {
		if chat.client != nil {
			chat.client.Close()
		}
	}
	a.closeTerminals()
}

func messageText(message pi.Message) string { return pi.TextOf(message) }

func buildTimeline(messages []pi.Message) []displayItem {
	var items []displayItem
	var turn []pi.Message
	turnKey := ""
	flush := func() {
		if len(turn) == 0 {
			return
		}
		items = append(items, displayItem{ID: "turn-" + turnKey, Kind: itemTurn, Key: turnKey, Messages: turn})
		turn, turnKey = nil, ""
	}
	for _, message := range messages {
		if message.Role == "toolResult" || message.Role == "system" || (message.Role == "custom" && message.Display != nil && !*message.Display) {
			continue
		}
		switch message.Role {
		case "user":
			flush()
			items = append(items, displayItem{ID: message.ID, Kind: itemUser, Messages: []pi.Message{message}})
		case "assistant":
			if len(turn) == 0 {
				turnKey = message.ID
			}
			turn = append(turn, message)
		default:
			flush()
			items = append(items, displayItem{ID: "note-" + message.ID, Kind: itemNote, Messages: []pi.Message{message}})
		}
	}
	flush()
	return items
}

func hasWork(message pi.Message) bool {
	if message.Role != "assistant" {
		return false
	}
	for _, block := range message.Content {
		if block.Type == "toolCall" || (block.Type == "thinking" && strings.TrimSpace(block.Thinking) != "") {
			return true
		}
	}
	return false
}

func collapsedTurns(messages []pi.Message) map[string]bool {
	collapsed := map[string]bool{}
	for _, item := range buildTimeline(messages) {
		if item.Kind != itemTurn {
			continue
		}
		for _, message := range item.Messages {
			if hasWork(message) {
				collapsed[item.Key] = true
				break
			}
		}
	}
	return collapsed
}

func collapseAllWork(chat *chatState) {
	for _, item := range buildTimeline(chat.Messages) {
		if item.Kind != itemTurn {
			continue
		}
		for _, message := range item.Messages {
			if hasWork(message) {
				chat.Collapsed[item.Key] = true
				break
			}
		}
	}
	chat.ExpandedBlocks = map[string]bool{}
}

func (a *app) visibleItems(chat *chatState) []displayItem {
	items := buildTimeline(chat.Messages)
	if chat.VisibleCount < len(items) {
		items = items[len(items)-chat.VisibleCount:]
	}
	return items
}

func (a *app) addProject(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		a.addError = "Choose a folder or paste its path."
		return
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		a.addError = "That path is not a folder."
		return
	}
	path = pi.CanonicalProjectPath(path)
	delete(a.removedProjects, path)
	for _, project := range a.projects {
		if project.Path == path {
			a.addOpen, a.addPath, a.addError = false, "", ""
			a.newChat(path)
			return
		}
	}
	project := pi.ProjectFromPath(path)
	a.projects = append([]Project{project}, a.projects...)
	a.expandedProjects[path] = true
	a.addOpen, a.addPath, a.addError = false, "", ""
	a.refreshProject(path)
	a.newChat(path)
}

func (a *app) removeProject(path string) {
	path = pi.CanonicalProjectPath(path)
	a.removedProjects[path] = true
	var projects []Project
	for _, project := range a.projects {
		if project.Path != path {
			projects = append(projects, project)
		}
	}
	a.projects = projects
	delete(a.expandedProjects, path)
	for _, session := range a.sessions[path] {
		delete(a.archivedSessions, session.Path)
	}
	delete(a.sessions, path)
	for id, chat := range a.chats {
		if chat.ProjectPath == path {
			a.closeChatTerminals(chat)
			chat.generation++
			if chat.client != nil {
				chat.client.Close()
			}
			delete(a.chats, id)
		}
	}
	if a.activeProject == path {
		a.activeProject, a.activeSession, a.draftChatID = "", "", ""
		if len(a.projects) > 0 {
			a.newChat(a.projects[0].Path)
		}
	}
	a.persist()
}

func (a *app) setArchived(path string, archived bool) {
	if archived {
		a.archivedSessions[path] = true
		if a.activeSession == path {
			a.newChat(a.activeProject)
		}
	} else {
		delete(a.archivedSessions, path)
	}
	a.persist()
}

func (a *app) evictClients() {
	now := time.Now()
	count := 0
	for _, chat := range a.chats {
		if chat.client == nil {
			continue
		}
		count++
		if chat != a.activeChat() && !chat.Running && now.Sub(chat.lastUsed) > clientIdleTTL {
			a.closeChatClient(chat)
			count--
		}
	}
	if count <= maxLiveClients {
		return
	}
	var candidates []*chatState
	for _, chat := range a.chats {
		if chat.client != nil && chat != a.activeChat() && !chat.Running {
			candidates = append(candidates, chat)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].lastUsed.Before(candidates[j].lastUsed) })
	for _, chat := range candidates {
		if count <= maxLiveClients {
			break
		}
		a.closeChatClient(chat)
		count--
	}
}

func (a *app) closeChatClient(chat *chatState) {
	// What pi still holds waits for the chat's next turn.
	if a.adoptQueue(chat) {
		a.persist()
	}
	chat.generation++
	chat.clientReady = nil
	if chat.client != nil {
		chat.client.Close()
		chat.client = nil
	}
}

var errClientClosed = errors.New("pi was closed")

func (a *app) ensureClient(chat *chatState) (*pi.Client, error) {
	if chat.client != nil {
		return chat.client, nil
	}
	if chat.clientReady != nil {
		<-chat.clientReady
		if chat.client != nil {
			return chat.client, nil
		}
		return nil, chat.clientErr
	}
	chat.generation++
	generation := chat.generation
	ready := make(chan struct{})
	chat.clientReady = ready
	chat.clientErr = nil
	if chat.ProjectPath == "" {
		return nil, errors.New("choose a project first")
	}
	client := pi.NewClient(pi.ClientOptions{
		ProjectPath: chat.ProjectPath, SessionPath: chat.Path,
		OnEvent: func(event pi.Event) {
			a.update(func() { a.handleEvent(chat, generation, event) })
		},
		OnExit: func(err error) {
			a.update(func() {
				if generation != chat.generation {
					return
				}
				chat.client = nil
				chat.liveAssistantID = ""
				chat.Running, chat.Starting, chat.LiveID = false, false, ""
				// pi goes with its queue, so what it still held waits for the
				// chat's next turn instead of disappearing with it.
				if a.adoptQueue(chat) {
					a.persist()
				}
				chat.Error = err.Error()
			})
		},
	})
	err := client.Start()
	started := make(chan struct{})
	a.update(func() {
		close(started)
		if generation == chat.generation {
			if err == nil {
				chat.client = client
				chat.lastUsed = time.Now()
				a.evictClients()
			} else {
				chat.clientErr = err
			}
		} else if err == nil {
			client.Close()
			err = errClientClosed
		}
		close(ready)
	})
	<-started
	<-ready
	if err != nil {
		return nil, err
	}
	if generation != chat.generation {
		return nil, errClientClosed
	}
	return client, nil
}

type chatContext struct {
	state    pi.SessionState
	messages []pi.Message
	tree     []*pi.TreeNode
	leaf     string
}

func readChatContext(ctx context.Context, client *pi.Client) (chatContext, error) {
	var result chatContext
	if err := client.Do(ctx, "get_state", nil, &result.state); err != nil {
		return result, err
	}
	var messages struct {
		Messages []pi.Message `json:"messages"`
	}
	if err := client.Do(ctx, "get_messages", nil, &messages); err != nil {
		return result, err
	}
	var tree struct {
		Tree   []*pi.TreeNode `json:"tree"`
		LeafID string         `json:"leafId"`
	}
	if err := client.Do(ctx, "get_tree", nil, &tree); err != nil {
		return result, err
	}
	for i := range messages.Messages {
		messages.Messages[i].ID = fmt.Sprintf("history-%d-%d", i, messages.Messages[i].Timestamp)
	}
	result.messages, result.tree, result.leaf = messages.Messages, tree.Tree, tree.LeafID
	return result, nil
}

func (a *app) send(chat *chatState, text string) {
	a.dispatch(chat, text, "")
}

// steer queues text for the current turn, after its tool calls and before the
// next model request.
func (a *app) steer(chat *chatState, text string) {
	a.dispatch(chat, text, "steer")
}

// followUp queues text for after the current turn and all its queued work.
func (a *app) followUp(chat *chatState, text string) {
	a.dispatch(chat, text, "followUp")
}

func (a *app) dispatch(chat *chatState, text, behavior string) {
	text = strings.TrimSpace(text)
	if chat != nil && len(chat.Images) == 0 && text == "" {
		return
	}
	if chat = a.resolveChat(chat); chat == nil {
		return
	}
	// pi owns the turn until it settles: a steer or follow-up queues once it
	// streams, and a turn that is still starting keeps the text in the composer.
	if chat.Running || chat.Loading {
		if behavior != "" && chat.Running && !chat.Starting {
			a.queueMessage(chat, text, behavior)
		}
		return
	}
	chat.ProjectPath = firstNonempty(chat.ProjectPath, a.activeProject)
	if chat.ProjectPath == "" {
		a.addOpen = true
		return
	}
	a.startTurn(chat, text)
}

// resolveChat picks the chat a message belongs to, opening a new one when the
// blank chat is showing. It reports nil when there is no project to work in.
func (a *app) resolveChat(chat *chatState) *chatState {
	if chat != nil && chat != a.blankChat {
		return chat
	}
	if a.activeProject == "" && len(a.projects) > 0 {
		a.activeProject = a.projects[0].Path
	}
	if a.activeProject == "" {
		a.addOpen = true
		return nil
	}
	a.newChat(a.activeProject)
	return a.activeChat()
}

// piDo sends one rpc command to a pi session. pi.Client.Do matches it.
type piDo func(ctx context.Context, command string, arguments map[string]any, result any) error

// useChosenModel moves pi's session onto the model the composer shows.
//
// pi answers set_model with the model it switched to instead of broadcasting a
// model_changed event, so the reply is folded into the state the UI reads.
// A session starts on pi's default model, and reading its state before the
// switch is what dropped the composer back to that default on send.
func (a *app) useChosenModel(ctx context.Context, do piDo, chosen *pi.Model, state *pi.SessionState) error {
	if chosen == nil || state == nil {
		return nil
	}
	if state.Model != nil && chosen.Key() == state.Model.Key() {
		return nil
	}
	var applied pi.Model
	if err := do(ctx, "set_model", map[string]any{"provider": chosen.Provider, "modelId": chosen.ID}, &applied); err != nil {
		return err
	}
	if !applied.Usable() {
		applied = *chosen
	}
	state.Model = &applied
	return nil
}

// startTurn runs text as a fresh turn on an idle chat.
func (a *app) startTurn(chat *chatState, text string) {
	if chat.Path != "" {
		delete(a.archivedSessions, chat.Path)
		// Write to a session and it moves to the top now, not when the turn ends.
		a.promoteSession(chat)
	}
	wasExisting := chat.Path != ""
	var requestedModel *pi.Model
	if a.modelChosen {
		requestedModel = a.findModel(a.modelKey)
	}
	localID := a.newMessageID("local")
	images := chat.takeImages()
	optimistic := pi.Message{ID: localID, Role: "user", Content: messageContent(text, images), Timestamp: time.Now().UnixMilli()}
	chat.pendingUserID = localID
	chat.Messages = append(chat.Messages, optimistic)
	chat.Running, chat.Starting, chat.Error, chat.Status = true, true, "", ""
	a.appError, chat.InputDraft = "", ""
	// What the app kept for this chat goes with this turn, the way it would
	// have gone with the turn it was queued for. It leaves the list once pi
	// takes it, so a quit until then still restores it.
	pending := chat.Pending
	// The next message, steering this turn, is typed in the same box: keep
	// the focus there rather than on the send button that started the turn.
	a.draftFocus.Focus()
	a.persist()
	var taken []queuedMessage
	go func() {
		client, err := a.ensureClient(chat)
		// Stopped while pi was still starting: no prompt goes out, and the
		// turn ends as if it had never been sent.
		stopped := err == nil && chat.stopRequested.Swap(false)
		if err == nil && !stopped {
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			var state pi.SessionState
			err = client.Do(ctx, "get_state", nil, &state)
			if err == nil {
				// Switch before anything reads the state, so pi's default model
				// never reaches the composer.
				err = a.useChosenModel(ctx, client.Do, requestedModel, &state)
			}
			if err == nil {
				a.update(func() {
					if state.SessionFile != "" && chat.Path == "" {
						a.adoptSessionPath(chat, state.SessionFile)
					}
					a.applyClientState(chat, state)
					a.syncThinking(chat)
				})
				messageCount := len(chat.Messages)
				a.update(func() { messageCount = len(chat.Messages) })
				if wasExisting && chat.Path != "" && state.MessageCount != messageCount-1 {
					var history chatContext
					if history, err = readChatContext(ctx, client); err == nil {
						a.update(func() {
							a.applyHistory(chat, history.messages, history.tree, history.leaf)
							a.applyClientState(chat, history.state)
							chat.Messages = append(chat.Messages, optimistic)
						})
					}
				}
				if err == nil && chat.thinkingChosen && chat.thinkingLevel != "" {
					err = client.Do(ctx, "set_thinking_level", map[string]any{"level": chat.thinkingLevel}, nil)
				}
			}
			if err == nil {
				err = client.Prompt(ctx, text, "", images)
			}
			if err == nil {
				taken = sendPending(ctx, client, pending)
			}
		}
		if err != nil {
			a.update(func() {
				chat.loadToken++
				chat.clientErr = err
			})
		}
		a.update(func() {
			chat.Starting = false
			chat.stopRequested.Store(false)
			chat.takePending(taken)
			if len(taken) > 0 {
				a.persist()
			}
			if err == nil && !stopped {
				return
			}
			chat.pendingUserID = ""
			chat.Running = false
			if err != nil {
				chat.Error = err.Error()
			}
			chat.Messages = dropMessage(chat.Messages, localID)
			a.putInComposer(chat, text)
			chat.restoreImages(images)
			a.persist()
		})
		if (err != nil || stopped) && wasExisting {
			// The turn never reached pi, so the file's mtime decides the order again.
			a.refreshProject(chat.ProjectPath)
		}
	}()
}

// queueMessage hands text to pi for the running turn. A steer appears in the
// transcript immediately; follow-up rows come from pi's queue events.
func (a *app) queueMessage(chat *chatState, text, behavior string) {
	client := chat.client
	if client == nil {
		chat.InputDraft = text
		return
	}
	images := chat.takeImages()
	steerID := ""
	if behavior == "steer" {
		steerID = a.addSteerBubble(chat, text, images)
	}
	chat.InputDraft, chat.Error = "", ""
	chat.rememberQueueImages(queuedMessage{Text: text, Behavior: behavior, Images: images})
	a.persist()
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		err := client.Prompt(ctx, text, behavior, images)
		a.update(func() {
			if err == nil {
				return
			}
			if steerID != "" {
				chat.removeSteerBubble(steerID)
			}
			chat.Error = err.Error()
			// What pi refused goes back in front of what was typed since.
			a.putInComposer(chat, text)
			chat.restoreImages(images)
			a.persist()
		})
	}()
}

// prependText puts text before the draft, ahead of what was typed after it.
func prependText(text, draft string) string {
	if text = strings.TrimSpace(text); text == "" {
		return draft
	}
	if draft = strings.TrimSpace(draft); draft != "" {
		text += "\n\n" + draft
	}
	return text
}

// putInComposer puts text ahead of the draft and leaves the caret after it.
func (a *app) putInComposer(chat *chatState, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	chat.InputDraft = prependText(text, chat.InputDraft)
	chat.draftCaretEnd = true
}

func messageContent(text string, images []pi.Image) []pi.ContentBlock {
	content := make([]pi.ContentBlock, 0, len(images)+1)
	if text != "" {
		content = append(content, pi.ContentBlock{Type: "text", Text: text})
	}
	for _, image := range images {
		content = append(content, pi.ContentBlock{Type: "image", Data: image.Data, MimeType: image.MimeType})
	}
	return content
}

func (chat *chatState) takeImages() []pi.Image {
	images := chat.Images
	chat.Images, chat.imageSources = nil, nil
	return images
}

func (chat *chatState) restoreImages(images []pi.Image) {
	if len(images) == 0 {
		return
	}
	chat.Images = append(images, chat.Images...)
	chat.imageSources = make([]ui.ImageSource, len(chat.Images))
	for i, image := range chat.Images {
		data, err := base64.StdEncoding.DecodeString(image.Data)
		if err == nil {
			chat.imageSources[i], _ = ui.DecodeImage(data)
		}
	}
}

// adoptQueue takes what pi still holds into the app's pending list: pi keeps a
// queued message only in memory, so it goes with the process.
func (a *app) adoptQueue(chat *chatState) bool {
	if len(chat.Queue.Steering) == 0 && len(chat.Queue.FollowUp) == 0 {
		return false
	}
	chat.Pending = append(chat.Pending, chat.syncQueue(chat.Queue)...)
	chat.Queue = pi.Queue{}
	chat.queueImages = nil
	a.ensurePendingSteerBubbles(chat)
	return true
}

func (a *app) addSteerBubble(chat *chatState, text string, images []pi.Image) string {
	message := pi.Message{
		ID: a.newMessageID("local"), Role: "user", Timestamp: time.Now().UnixMilli(),
		Content: messageContent(text, images),
	}
	chat.pendingSteers = append(chat.pendingSteers, message)
	chat.Messages = append(chat.Messages, message)
	return message.ID
}

func (chat *chatState) removeSteerBubble(id string) {
	for i, message := range chat.pendingSteers {
		if message.ID == id {
			chat.pendingSteers = append(chat.pendingSteers[:i], chat.pendingSteers[i+1:]...)
			break
		}
	}
	chat.Messages = dropMessage(chat.Messages, id)
}

// restoreSteerBubbles puts optimistic steers back after history replaces the
// transcript, then restores any pending steers loaded without their UI state.
func (a *app) restoreSteerBubbles(chat *chatState) {
	chat.Messages = append(chat.Messages, chat.pendingSteers...)
	a.ensurePendingSteerBubbles(chat)
}

func (a *app) ensurePendingSteerBubbles(chat *chatState) {
	available := map[string]int{}
	for _, message := range chat.pendingSteers {
		available[messageText(message)]++
	}
	for _, item := range chat.Pending {
		if item.Behavior != "steer" {
			continue
		}
		if available[item.Text] > 0 {
			available[item.Text]--
			continue
		}
		a.addSteerBubble(chat, item.Text, item.Images)
	}
}

func (chat *chatState) takeSteerBubble(message pi.Message) string {
	if len(chat.pendingSteers) == 0 {
		return ""
	}
	index := 0
	text := messageText(message)
	for i, pending := range chat.pendingSteers {
		if messageText(pending) == text {
			index = i
			break
		}
	}
	id := chat.pendingSteers[index].ID
	chat.pendingSteers = append(chat.pendingSteers[:index], chat.pendingSteers[index+1:]...)
	return id
}

func (chat *chatState) isPendingSteer(id string) bool {
	for _, message := range chat.pendingSteers {
		if message.ID == id {
			return true
		}
	}
	return false
}

// queuedMessages lists a queue in delivery order: steering first, then
// follow-ups, each group keeping its own order.
func queuedMessages(queue pi.Queue) []queuedMessage {
	items := make([]queuedMessage, 0, len(queue.Steering)+len(queue.FollowUp))
	for _, text := range queue.Steering {
		items = append(items, queuedMessage{Text: text, Behavior: "steer"})
	}
	for _, text := range queue.FollowUp {
		items = append(items, queuedMessage{Text: text, Behavior: "followUp"})
	}
	return items
}

func (chat *chatState) rememberQueueImages(item queuedMessage) {
	if len(item.Images) > 0 {
		chat.queueImages = append(chat.queueImages, item)
	}
}

func (chat *chatState) queueItems(queue pi.Queue) []queuedMessage {
	items := queuedMessages(queue)
	remaining := append([]queuedMessage(nil), chat.queueImages...)
	for i, item := range items {
		for j, known := range remaining {
			if item.Text == known.Text && item.Behavior == known.Behavior {
				items[i].Images = known.Images
				remaining = append(remaining[:j:j], remaining[j+1:]...)
				break
			}
		}
	}
	return items
}

func (chat *chatState) syncQueue(queue pi.Queue) []queuedMessage {
	items := chat.queueItems(queue)
	chat.queueImages = nil
	for _, item := range items {
		chat.rememberQueueImages(item)
	}
	return items
}

func (chat *chatState) takeQueueItem(behavior string, index int) queuedMessage {
	items := chat.syncQueue(chat.Queue)
	for i, item := range items {
		if item.Behavior != behavior {
			continue
		}
		if index == 0 {
			chat.queueImages = nil
			for _, kept := range append(items[:i:i], items[i+1:]...) {
				chat.rememberQueueImages(kept)
			}
			return item
		}
		index--
	}
	return queuedMessage{}
}

// queuedRow is one message of the queue the composer shows, and where the list
// it comes from keeps it.
type queuedRow struct {
	queuedMessage
	Local bool // in the app's pending list rather than pi's queue
	Index int  // in the list its source keeps
}

// queuedRows lists follow-ups kept by the app, then those held by pi. Steers
// are shown as transcript bubbles instead of queue rows.
func (chat *chatState) queuedRows() []queuedRow {
	rows := make([]queuedRow, 0, len(chat.Pending)+len(chat.Queue.FollowUp))
	for i, item := range chat.Pending {
		if item.Behavior == "followUp" {
			rows = append(rows, queuedRow{queuedMessage: item, Local: true, Index: i})
		}
	}
	for i, item := range chat.queueItems(chat.Queue) {
		if item.Behavior == "followUp" {
			rows = append(rows, queuedRow{queuedMessage: item, Index: i})
		}
	}
	return rows
}

// dropMessage returns the messages without the one with id.
func dropMessage(messages []pi.Message, id string) []pi.Message {
	kept := make([]pi.Message, 0, len(messages))
	for _, message := range messages {
		if message.ID != id {
			kept = append(kept, message)
		}
	}
	return kept
}

func (a *app) deleteQueued(chat *chatState, row queuedRow) {
	a.draftFocus.Focus()
	a.removeQueued(chat, row, "")
}

// editQueued drops a queued message and puts its text back in the composer.
func (a *app) editQueued(chat *chatState, row queuedRow) {
	a.draftFocus.Focus()
	a.removeQueued(chat, row, row.Text)
}

// steerQueued sends one queued message ahead of the rest: pi takes it as a
// steer while it runs, and as the next turn when it is idle.
func (a *app) steerQueued(chat *chatState, row queuedRow) {
	a.draftFocus.Focus()
	if row.Local {
		if chat.Loading {
			return
		}
		chat.Pending = removeQueuedAt(chat.Pending, row.Index)
		a.persist()
		a.deliverQueued(chat, row.queuedMessage)
		return
	}
	a.rewriteQueue(chat, row, true, "")
}

// deliverQueued gives a queued message to pi on its own: a steer for the turn
// that runs, or a turn of its own when pi is idle.
func (a *app) deliverQueued(chat *chatState, item queuedMessage) {
	chat.restoreImages(item.Images)
	if chat.Running {
		a.queueMessage(chat, item.Text, "steer")
		return
	}
	a.dispatch(chat, item.Text, "")
}

// removeQueued drops one queued message, leaving text in the composer in its
// place. pi has no command for one message, so its queue is cleared and the
// others are queued again in delivery order.
func (a *app) removeQueued(chat *chatState, row queuedRow, text string) {
	if row.Local {
		chat.Pending = removeQueuedAt(chat.Pending, row.Index)
		a.putInComposer(chat, text)
		chat.restoreImages(row.Images)
		a.persist()
		return
	}
	a.rewriteQueue(chat, row, false, text)
}

// rewriteQueue clears pi's queue, optionally steers the selected message, and
// replays the rest. Non-empty text is returned to the composer.
func (a *app) rewriteQueue(chat *chatState, row queuedRow, steer bool, text string) {
	client := chat.client
	if client == nil {
		return
	}
	steerID := ""
	if steer {
		steerID = a.addSteerBubble(chat, row.Text, row.Images)
	}
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		queue, err := client.ClearQueue(ctx)
		if err != nil {
			a.update(func() {
				if steerID != "" {
					chat.removeSteerBubble(steerID)
				}
				chat.Error = err.Error()
			})
			return
		}
		// pi may have delivered it before the click: then it is in the column
		// already, and steering it again would repeat it.
		selected := hasQueued(queue, row)
		if selected {
			row.Images = chat.takeQueueItem(row.Behavior, row.Index).Images
		} else {
			chat.syncQueue(queue)
		}
		var steerErr error
		if steer && selected {
			steerErr = client.Prompt(ctx, row.Text, "steer", row.Images)
		}
		remaining := chat.syncQueue(withoutQueued(queue, row))
		var unsent []queuedMessage
		for i, item := range remaining {
			if err := client.Prompt(ctx, item.Text, item.Behavior, item.Images); err != nil {
				unsent = remaining[i:]
				break
			}
		}
		a.update(func() {
			if steerID != "" && !selected {
				chat.removeSteerBubble(steerID)
			}
			if steerErr != nil {
				chat.Error = steerErr.Error()
				chat.Pending = append([]queuedMessage{row.queuedMessage}, chat.Pending...)
			}
			a.putInComposer(chat, text)
			if selected {
				chat.restoreImages(row.Images)
			}
			if len(unsent) > 0 {
				// pi did not take these back: they wait for the next turn.
				chat.Pending = append(unsent, chat.Pending...)
			}
			a.persist()
		})
	}()
}

// withoutQueued returns the queue without the row's message.
func withoutQueued(queue pi.Queue, row queuedRow) pi.Queue {
	if !hasQueued(queue, row) {
		return queue
	}
	texts := queue.Steering
	if row.Behavior == "followUp" {
		texts = queue.FollowUp
	}
	texts = append(append([]string{}, texts[:row.Index]...), texts[row.Index+1:]...)
	if row.Behavior == "followUp" {
		queue.FollowUp = texts
	} else {
		queue.Steering = texts
	}
	return queue
}

// hasQueued reports whether the queue still holds the row's message.
func hasQueued(queue pi.Queue, row queuedRow) bool {
	texts := queue.Steering
	if row.Behavior == "followUp" {
		texts = queue.FollowUp
	}
	return row.Index >= 0 && row.Index < len(texts)
}

func removeQueuedAt(items []queuedMessage, index int) []queuedMessage {
	if index < 0 || index >= len(items) {
		return items
	}
	kept := make([]queuedMessage, 0, len(items)-1)
	kept = append(kept, items[:index]...)
	return append(kept, items[index+1:]...)
}

// sendPending queues the messages the app kept for a turn pi has just taken,
// oldest first. It returns the ones pi accepted.
func sendPending(ctx context.Context, client *pi.Client, pending []queuedMessage) []queuedMessage {
	for i, item := range pending {
		if err := client.Prompt(ctx, item.Text, item.Behavior, item.Images); err != nil {
			return pending[:i]
		}
	}
	return pending
}

// takePending drops from the app's list the messages pi took.
func (chat *chatState) takePending(taken []queuedMessage) {
	for _, item := range taken {
		for i, kept := range chat.Pending {
			if kept.Text == item.Text && kept.Behavior == item.Behavior && sameImages(kept.Images, item.Images) {
				chat.Pending = removeQueuedAt(chat.Pending, i)
				break
			}
		}
	}
}

func sameImages(left, right []pi.Image) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// stopTurn aborts the turn and keeps pi's queue for the chat's next turn: an
// abort leaves queued messages in the session and pi keeps running them.
func (a *app) stopTurn(chat *chatState) {
	client := chat.client
	if client == nil {
		a.adoptQueue(chat)
		chat.Running, chat.Starting, chat.Status, chat.LiveID = false, false, "", ""
		a.persist()
		return
	}
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		queue, clearErr := client.ClearQueue(ctx)
		abortErr := client.Do(ctx, "abort", nil, nil)
		a.update(func() {
			if clearErr == nil {
				chat.Queue = queue
			}
			// What pi held waits for the next turn rather than dying with the
			// abort.
			a.adoptQueue(chat)
			a.persist()
			if err := firstError(clearErr, abortErr); err != nil {
				chat.Error = err.Error()
			}
			if chat.Running {
				chat.Running, chat.Starting, chat.Status, chat.LiveID = false, false, "", ""
			}
		})
	}()
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (a *app) stop(chat *chatState) {
	if !chat.Running {
		return
	}
	if chat.client == nil {
		// pi has not been sent the turn yet, so it stops before the prompt
		// instead of aborting a run that does not exist.
		chat.stopRequested.Store(true)
		return
	}
	chat.Status = "Stopping…"
	// Clear first: an abort leaves queued messages in the session and pi
	// keeps running them.
	a.stopTurn(chat)
}

func (a *app) handleEvent(chat *chatState, generation int64, event pi.Event) {
	if generation != chat.generation {
		return
	}
	chat.lastUsed = time.Now()
	switch event.Type {
	case "agent_start", "turn_start":
		chat.Running, chat.Starting, chat.Status = true, false, ""
	case "message_start":
		if event.Message == nil {
			return
		}
		raw := *event.Message
		chat.syncQueue(chat.Queue)
		if raw.Role == "user" {
			id := chat.pendingUserID
			if id != "" {
				chat.pendingUserID = ""
			} else {
				id = chat.takeSteerBubble(raw)
			}
			if id != "" {
				chat.openMessageID = id
				raw.ID = id
				found := false
				for i := range chat.Messages {
					if chat.Messages[i].ID == id {
						chat.Messages[i] = raw
						found = true
						break
					}
				}
				if !found {
					chat.Messages = append(chat.Messages, raw)
				}
				a.refreshBranchTreeLater(chat)
				return
			}
		}
		id := a.newMessageID(raw.Role)
		if raw.Role == "assistant" {
			id = a.newMessageID("assistant")
			chat.liveAssistantID, chat.LiveID = id, id
		}
		chat.openMessageID = id
		raw.ID = id
		chat.Messages = append(chat.Messages, raw)
	case "message_update":
		if chat.liveAssistantID != "" {
			chat.Messages = event.Apply(chat.Messages, chat.liveAssistantID)
		}
	case "message_end":
		if event.Message == nil {
			return
		}
		raw := *event.Message
		id := chat.openMessageID
		if id == "" {
			id = a.newMessageID(raw.Role)
		}
		found := false
		for i := range chat.Messages {
			if chat.Messages[i].ID == id {
				raw.ID = id
				chat.Messages[i] = raw
				found = true
				break
			}
		}
		if !found {
			raw.ID = id
			chat.Messages = append(chat.Messages, raw)
		}
		if raw.Role == "assistant" {
			chat.liveAssistantID, chat.LiveID = "", ""
		}
		chat.openMessageID = ""
	case "agent_end":
		if event.WillRetry {
			return
		}
		client := chat.client
		if client == nil {
			return
		}
		go func() {
			time.Sleep(750 * time.Millisecond)
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			var state pi.SessionState
			err := client.Do(ctx, "get_state", nil, &state)
			a.update(func() {
				if err != nil {
					return
				}
				if generation == chat.generation && chat.Running && chat.Status == "" && !state.IsStreaming && !state.IsCompacting && state.PendingCount == 0 {
					a.settleChat(chat)
				}
			})
		}()
	case "model_changed":
		if event.Model != nil {
			a.applyClientState(chat, pi.SessionState{Model: event.Model})
		}
	case "thinking_level_changed":
		if pi.ValidThinkingLevel(event.Level) {
			chat.thinkingLevel = event.Level
			if chat == a.activeChat() {
				a.thinkingLevel = event.Level
			}
		}
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		if event.ToolCallID == "" {
			return
		}
		run := chat.ToolRuns[event.ToolCallID]
		if event.Args != nil {
			run.Args = event.Args
		}
		run.Running = event.Type != "tool_execution_end"
		if event.PartialResult != nil {
			run.Result = event.PartialResult.Text()
		}
		if event.Result != nil {
			run.Result = event.Result.Text()
		}
		run.IsError, run.DurationMS = event.IsError, event.DurationMS
		chat.ToolRuns[event.ToolCallID] = run
	case "agent_settled":
		a.settleChat(chat)
	case "queue_update":
		chat.Queue = pi.Queue{Steering: event.Steering, FollowUp: event.FollowUp}
		chat.syncQueue(chat.Queue)
	case "auto_retry_start":
		chat.Status = fmt.Sprintf("Retrying · attempt %d", event.Attempt)
		if event.MaxAttempts > 0 {
			chat.Status += fmt.Sprintf(" of %d", event.MaxAttempts)
		}
	case "auto_retry_end":
		if !event.Success {
			chat.Status = "Retry failed: " + event.FinalError
		} else {
			chat.Status = ""
		}
	case "compaction_start":
		chat.Status = "Compacting context…"
	case "compaction_end":
		if event.ErrorMessage != "" {
			chat.Status = "Compaction failed: " + event.ErrorMessage
		} else {
			chat.Status = ""
		}
	case "session_info_changed":
		name := pi.CleanTitle(event.Name)
		for i, session := range a.sessions[chat.ProjectPath] {
			if session.Path == chat.Path && name != "" {
				a.sessions[chat.ProjectPath][i].Title = name
				a.persist()
			}
		}
	}
}

func (a *app) settleChat(chat *chatState) {
	chat.liveAssistantID = ""
	chat.Running, chat.Starting, chat.LiveID, chat.Status = false, false, "", ""
	chat.Queue = pi.Queue{}
	chat.queueImages = nil
	collapseAllWork(chat)
	a.refreshBranchTreeLater(chat)
	a.bumpSession(chat)
	a.trimChatStates()
}

func (a *app) bumpSession(chat *chatState) {
	if chat.ProjectPath == "" || chat.Path == "" {
		return
	}
	for _, session := range a.sessions[chat.ProjectPath] {
		if session.Path == chat.Path && session.Title == "New chat" {
			a.refreshProject(chat.ProjectPath)
			return
		}
	}
	if a.promoteSession(chat) {
		a.persist()
		return
	}
	a.refreshProject(chat.ProjectPath)
}

// promoteSession moves chat's session to the front of its project list and
// stamps it as used now. The sidebar follows the action instead of waiting for
// the scan that runs after a turn.
func (a *app) promoteSession(chat *chatState) bool {
	if chat.ProjectPath == "" || chat.Path == "" {
		return false
	}
	list := a.sessions[chat.ProjectPath]
	for i, session := range list {
		if session.Path != chat.Path {
			continue
		}
		session.Modified = time.Now().UnixMilli()
		a.sessions[chat.ProjectPath] = append([]pi.Session{session}, append(list[:i], list[i+1:]...)...)
		return true
	}
	return false
}

func (a *app) refreshBranchTreeLater(chat *chatState) {
	client := chat.client
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		var data struct {
			Tree   []*pi.TreeNode `json:"tree"`
			LeafID string         `json:"leafId"`
		}
		if client.Do(ctx, "get_tree", nil, &data) == nil {
			a.update(func() {
				chat.BranchTree = pi.ProjectBranchTree(data.Tree)
				chat.BranchLeafID, chat.BranchError = data.LeafID, ""
			})
		}
	}()
}

func (a *app) chooseModel(key string) {
	model := a.findModel(key)
	if model == nil {
		return
	}
	if a.activeChat() == a.blankChat {
		a.newChat(a.activeProject)
	}
	chat := a.activeChat()
	previousKey, previousLevel, previousLevels := a.modelKey, chat.thinkingLevel, chat.thinkingLevels
	a.modelKey, a.modelChosen = key, true
	chat.modelKey, chat.modelChosen = key, true
	if chat.client == nil {
		levels := pi.SupportedThinkingLevels(model)
		level := pi.ClampThinkingLevel(model, chat.thinkingLevel)
		chat.thinkingLevel, chat.thinkingLevels = level, levels
		a.thinkingLevel, a.thinkingLevels = level, levels
		return
	}
	client := chat.client
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		err := client.Do(ctx, "set_model", map[string]any{"provider": model.Provider, "modelId": model.ID}, nil)
		var state pi.SessionState
		if err == nil {
			err = client.Do(ctx, "get_state", nil, &state)
		}
		a.update(func() {
			if err != nil {
				a.modelKey, chat.modelKey = previousKey, previousKey
				chat.thinkingLevel, chat.thinkingLevels = previousLevel, previousLevels
				a.thinkingLevel, a.thinkingLevels = previousLevel, previousLevels
				chat.Error = err.Error()
				return
			}
			a.applyClientState(chat, state)
			a.syncThinking(chat)
		})
	}()
}

func (a *app) syncThinking(chat *chatState) {
	client := chat.client
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		var data struct {
			Levels []string `json:"levels"`
		}
		_ = client.Do(ctx, "get_available_thinking_levels", nil, &data)
		a.update(func() {
			var levels []string
			for _, level := range data.Levels {
				if pi.ValidThinkingLevel(level) {
					levels = append(levels, level)
				}
			}
			if len(levels) == 0 {
				levels = pi.SupportedThinkingLevels(a.findModel(chat.modelKey))
			}
			chat.thinkingLevels = levels
			if chat == a.activeChat() {
				a.thinkingLevels = levels
			}
		})
	}()
}

func (a *app) chooseThinking(level string) {
	if !pi.ValidThinkingLevel(level) {
		return
	}
	if a.activeChat() == a.blankChat {
		a.newChat(a.activeProject)
	}
	chat := a.activeChat()
	level = pi.ClampThinkingLevel(a.findModel(a.modelKey), level)
	previousLevel, previousChosen := chat.thinkingLevel, chat.thinkingChosen
	chat.thinkingLevel, chat.thinkingChosen = level, true
	a.thinkingLevel, a.thinkingChosen = level, true
	if chat.client == nil {
		return
	}
	client := chat.client
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		err := client.Do(ctx, "set_thinking_level", map[string]any{"level": level}, nil)
		a.update(func() {
			if err != nil {
				chat.thinkingLevel, chat.thinkingChosen = previousLevel, previousChosen
				a.thinkingLevel, a.thinkingChosen = previousLevel, previousChosen
				chat.Error = err.Error()
				return
			}
			a.syncThinking(chat)
		})
	}()
}

func (a *app) beginEdit(chat *chatState, message pi.Message) {
	if chat.Running || chat.Loading || message.Role != "user" {
		return
	}
	a.edit = &messageEdit{ChatID: chat.ID, MessageID: message.ID, Draft: messageText(message)}
}

func runBranchCommand(ctx context.Context, client *pi.Client, command, entryID string) error {
	return client.Do(ctx, "prompt", map[string]any{"message": "/" + command + " " + entryID}, nil)
}

func navigateTreeTarget(ctx context.Context, client *pi.Client, targetID string) (string, error) {
	var before struct {
		Tree   []*pi.TreeNode `json:"tree"`
		LeafID string         `json:"leafId"`
	}
	if err := client.Do(ctx, "get_tree", nil, &before); err != nil {
		return "", err
	}
	target := pi.TreeEntry(before.Tree, targetID)
	if target == nil {
		return "", errors.New("that branch is no longer in the session")
	}
	expectedLeaf := targetID
	if target.Type == "custom_message" || (target.Type == "message" && (target.Role == "user" || (target.Message != nil && target.Message.Role == "user"))) {
		expectedLeaf = target.ParentID
	}
	if err := runBranchCommand(ctx, client, pi.BranchNavigateCommand, targetID); err != nil {
		return "", err
	}
	var after struct {
		LeafID string `json:"leafId"`
	}
	if err := client.Do(ctx, "get_tree", nil, &after); err != nil {
		return "", err
	}
	if after.LeafID != expectedLeaf {
		return "", errors.New("pi could not switch to that branch")
	}
	return before.LeafID, nil
}

func (a *app) chooseBranch(leafID string) {
	chat := a.activeChat()
	if chat == a.blankChat || chat.Path == "" || chat.Running || chat.Loading || chat.BranchBusy || leafID == chat.BranchLeafID {
		return
	}
	chat.BranchBusy, chat.BranchError = true, ""
	go func() {
		client, err := a.ensureClient(chat)
		if err == nil {
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			_, err = navigateTreeTarget(ctx, client, leafID)
			var context chatContext
			if err == nil {
				context, err = readChatContext(ctx, client)
			}
			a.update(func() {
				if err != nil {
					chat.BranchBusy, chat.BranchError = false, err.Error()
					return
				}
				chat.loadToken++
				a.applyClientState(chat, context.state)
				a.applyHistory(chat, context.messages, context.tree, context.leaf)
			})
			return
		}
		a.update(func() { chat.BranchBusy, chat.BranchError = false, err.Error() })
	}()
}

func resolveUserEntryID(ctx context.Context, client *pi.Client, chat *chatState, message pi.Message) (string, error) {
	if message.EntryID != "" {
		return message.EntryID, nil
	}
	var data struct {
		Messages []struct {
			EntryID string `json:"entryId"`
			Text    string `json:"text"`
		} `json:"messages"`
	}
	if err := client.Do(ctx, "get_fork_messages", nil, &data); err != nil {
		return "", err
	}
	var users []pi.Message
	for _, candidate := range chat.Messages {
		if candidate.Role == "user" && strings.TrimSpace(messageText(candidate)) != "" {
			users = append(users, candidate)
		}
	}
	target := -1
	for i, candidate := range users {
		if candidate.ID == message.ID {
			target = i
			break
		}
	}
	candidateIndex := len(data.Messages) - 1
	for i := len(users) - 1; i >= 0; i-- {
		text := strings.TrimSpace(messageText(users[i]))
		for candidateIndex >= 0 && strings.TrimSpace(data.Messages[candidateIndex].Text) != text {
			candidateIndex--
		}
		if candidateIndex < 0 {
			break
		}
		if i == target {
			return data.Messages[candidateIndex].EntryID, nil
		}
		candidateIndex--
	}
	return "", errors.New("could not find that message in the pi session")
}

func (a *app) saveEditedMessage() {
	edit := a.edit
	if edit == nil || edit.Saving {
		return
	}
	chat := a.chats[edit.ChatID]
	text := strings.TrimSpace(edit.Draft)
	if chat == nil || text == "" || chat.Running || chat.Loading {
		return
	}
	var message *pi.Message
	for i := range chat.Messages {
		if chat.Messages[i].ID == edit.MessageID && chat.Messages[i].Role == "user" {
			message = &chat.Messages[i]
			break
		}
	}
	if message == nil {
		a.edit = nil
		return
	}
	messageCopy := *message
	edit.Saving = true
	chat.BranchBusy, chat.BranchError = true, ""
	delete(a.archivedSessions, chat.Path)
	pending := chat.Pending
	var taken []queuedMessage
	go func() {
		client, err := a.ensureClient(chat)
		if err == nil {
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			var entryID, previousLeaf string
			snapshot := append([]pi.Message(nil), chat.Messages...)
			entryID, err = resolveUserEntryID(ctx, client, &chatState{Messages: snapshot}, messageCopy)
			if err == nil {
				previousLeaf, err = navigateTreeTarget(ctx, client, entryID)
			}
			var context chatContext
			if err == nil {
				context, err = readChatContext(ctx, client)
			}
			localID := a.newMessageID("local")
			if err == nil {
				a.update(func() {
					a.applyHistory(chat, context.messages, context.tree, context.leaf)
					chat.pendingUserID = localID
					chat.Messages = append(chat.Messages, pi.Message{ID: localID, Role: "user", Content: []pi.ContentBlock{{Type: "text", Text: text}}, Timestamp: time.Now().UnixMilli()})
					chat.Running, chat.Starting = true, true
					a.edit = nil
				})
				err = client.Prompt(ctx, text, "", nil)
			}
			if err == nil {
				taken = sendPending(ctx, client, pending)
			}
			if err != nil && previousLeaf != "" {
				if _, restoreErr := navigateTreeTarget(ctx, client, previousLeaf); restoreErr == nil {
					if restored, readErr := readChatContext(ctx, client); readErr == nil {
						a.update(func() { a.applyHistory(chat, restored.messages, restored.tree, restored.leaf) })
					}
				}
			}
			a.update(func() {
				chat.BranchBusy, chat.Starting = false, false
				chat.takePending(taken)
				if len(taken) > 0 {
					a.persist()
				}
				if err != nil {
					chat.pendingUserID = ""
					chat.Running, chat.Error = false, err.Error()
					if a.edit == nil {
						a.edit = &messageEdit{ChatID: edit.ChatID, MessageID: edit.MessageID, Draft: text}
					}
					chat.Messages = dropMessage(chat.Messages, localID)
				}
			})
			return
		}
		a.update(func() {
			chat.BranchBusy = false
			edit.Saving = false
			chat.Error = err.Error()
		})
	}()
}

func (a *app) forkTurn(chat *chatState, turn displayItem) {
	if chat == a.blankChat || chat.Path == "" || chat.Running || chat.Loading || a.forkingTurnID != "" {
		return
	}
	var assistant *pi.Message
	for i := len(turn.Messages) - 1; i >= 0; i-- {
		if turn.Messages[i].Role == "assistant" {
			assistant = &turn.Messages[i]
			break
		}
	}
	if assistant == nil {
		return
	}
	assistantCopy := *assistant
	a.forkingTurnID = turn.ID
	chat.Error = ""
	go func() {
		client, err := a.ensureClient(chat)
		if err == nil {
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			entryID, resolveErr := resolveAssistantEntryID(ctx, client, assistantCopy)
			err = resolveErr
			if err == nil {
				err = runBranchCommand(ctx, client, pi.BranchForkAtCommand, entryID)
			}
			var state pi.SessionState
			if err == nil {
				err = client.Do(ctx, "get_state", nil, &state)
			}
			if err == nil && (state.SessionFile == "" || state.SessionFile == chat.Path) {
				err = errors.New("fork was cancelled")
			}
			previousPath := chat.Path
			if err == nil {
				a.update(func() {
					chat.loadToken++
					title := "New chat"
					for _, session := range a.sessions[chat.ProjectPath] {
						if session.Path == previousPath {
							title = session.Title
						}
					}
					forkTitle := pi.NextForkTitle(title, a.sessions[chat.ProjectPath])
					a.adoptSessionPath(chat, state.SessionFile)
					a.sessions[chat.ProjectPath][0].Title = forkTitle
					go func() {
						ctx, cancel := pi.StartTimeout()
						defer cancel()
						_ = client.Do(ctx, "set_session_name", map[string]any{"name": forkTitle}, nil)
					}()
					a.refreshBranchTreeLater(chat)
					a.loadChatContextAfterFork(chat, client)
				})
				return
			}
		}
		a.update(func() {
			chat.Error = err.Error()
			a.forkingTurnID = ""
		})
	}()
}

func resolveAssistantEntryID(ctx context.Context, client *pi.Client, message pi.Message) (string, error) {
	if message.EntryID != "" {
		return message.EntryID, nil
	}
	var data struct {
		Entries []pi.Entry `json:"entries"`
	}
	if err := client.Do(ctx, "get_entries", nil, &data); err != nil {
		return "", err
	}
	target := strings.TrimSpace(messageText(message))
	for i := len(data.Entries) - 1; i >= 0; i-- {
		entry := data.Entries[i]
		if entry.Type == "message" && entry.Message != nil && entry.Message.Role == "assistant" && strings.TrimSpace(messageText(*entry.Message)) == target {
			return entry.ID, nil
		}
	}
	return "", errors.New("could not find that response in the pi session")
}

func (a *app) loadChatContextAfterFork(chat *chatState, client *pi.Client) {
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		context, err := readChatContext(ctx, client)
		a.update(func() {
			a.forkingTurnID = ""
			if err != nil {
				chat.Error = err.Error()
				return
			}
			a.applyClientState(chat, context.state)
			a.applyHistory(chat, context.messages, context.tree, context.leaf)
			chat.Running, chat.Starting, chat.Loading, chat.LiveID = false, false, false, ""
			chat.pendingUserID, chat.liveAssistantID, chat.openMessageID = "", "", ""
			chat.VisibleCount = pageSize
			a.edit = nil
		})
	}()
}
