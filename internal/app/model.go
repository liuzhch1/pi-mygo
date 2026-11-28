package app

import (
	"context"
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
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/liuzhch1/pi-mygo/internal/pi"
)

const (
	visibleSessions = 5
	pageSize        = 50
	maxChats        = 8
	maxLiveClients  = 3
	chatCacheTTL    = 10 * time.Minute
	clientIdleTTL   = 10 * time.Minute
	draftSaveDelay  = 400 * time.Millisecond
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
	InputDrafts      []persistedInputDraft   `json:"inputDrafts,omitempty"`
}

type persistedInputDraft struct {
	ProjectPath string `json:"projectPath"`
	SessionPath string `json:"sessionPath,omitempty"`
	Text        string `json:"text"`
}

type Project = pi.Project

type chatState struct {
	ID          string
	Path        string
	ProjectPath string

	Messages       []pi.Message
	ToolRuns       map[string]pi.ToolRun
	Collapsed      map[string]bool
	ExpandedBlocks map[string]bool
	Running        bool
	Loading        bool
	Status         string
	Error          string
	LiveID         string
	VisibleCount   int
	BranchTree     []*pi.BranchNode
	BranchLeafID   string
	BranchBusy     bool
	BranchError    string
	InputDraft     string

	client          *pi.Client
	clientReady     chan struct{}
	clientErr       error
	generation      int64
	loadToken       int64
	lastUsed        time.Time
	loaded          bool
	loadedAt        time.Time
	mtimeMS         float64
	size            int64
	pendingUserID   string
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

	storePath        string
	projects         []Project
	removedProjects  map[string]bool
	sessions         map[string][]pi.Session
	expandedProjects map[string]bool
	archivedSessions map[string]bool
	showAllSessions  map[string]bool
	activeProject    string
	activeSession    string
	draftChatID      string
	booted           bool
	sidebarOpen      bool
	sidebarWidth     float32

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

func newApp() *app {
	return &app{
		projects: []Project{}, removedProjects: map[string]bool{}, sessions: map[string][]pi.Session{},
		expandedProjects: map[string]bool{}, archivedSessions: map[string]bool{}, showAllSessions: map[string]bool{},
		sidebarOpen: true, sidebarWidth: 278, chats: map[string]*chatState{}, jobs: map[string]bool{},
		blankChat: newChat("", "", ""),
	}
}

func (a *app) newMessageID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixMilli(), a.sequence.Add(1))
}

func newChatID(projectPath string) string {
	return "new-chat:" + pi.CanonicalProjectPath(projectPath)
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
			if state.SidebarWidth >= 190 && state.SidebarWidth <= 440 {
				a.sidebarWidth = state.SidebarWidth
			}
			for _, draft := range state.InputDrafts {
				projectPath := pi.CanonicalProjectPath(draft.ProjectPath)
				if !seen[projectPath] || draft.Text == "" {
					continue
				}
				id, path := newChatID(projectPath), ""
				if draft.SessionPath != "" {
					id, path = draft.SessionPath, draft.SessionPath
				}
				a.ensureChat(id, projectPath, path).InputDraft = draft.Text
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
		ExpandedProjects: mapKeys(a.expandedProjects), ArchivedSessions: mapKeys(a.archivedSessions),
	}
	for _, chat := range a.chats {
		if chat.ProjectPath != "" && chat.InputDraft != "" {
			state.InputDrafts = append(state.InputDrafts, persistedInputDraft{
				ProjectPath: chat.ProjectPath, SessionPath: chat.Path, Text: chat.InputDraft,
			})
		}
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
	if chat != nil && reusableNewChat(chat) && chat.client == nil && chat.clientReady == nil && chat.InputDraft == "" {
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
				chat.Running, chat.Loading, chat.LiveID = false, false, ""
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
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if chat == nil || chat == a.blankChat {
		if a.activeProject == "" && len(a.projects) > 0 {
			a.activeProject = a.projects[0].Path
		}
		if a.activeProject == "" {
			a.addOpen = true
			return
		}
		a.newChat(a.activeProject)
		chat = a.activeChat()
	}
	if chat.Running || chat.Loading {
		return
	}
	chat.ProjectPath = firstNonempty(chat.ProjectPath, a.activeProject)
	if chat.ProjectPath == "" {
		a.addOpen = true
		return
	}
	if chat.Path != "" {
		delete(a.archivedSessions, chat.Path)
	}
	wasExisting := chat.Path != ""
	var requestedModel *pi.Model
	if a.modelChosen {
		requestedModel = a.findModel(a.modelKey)
	}
	localID := a.newMessageID("local")
	optimistic := pi.Message{ID: localID, Role: "user", Content: []pi.ContentBlock{{Type: "text", Text: text}}, Timestamp: time.Now().UnixMilli()}
	chat.pendingUserID = localID
	chat.Messages = append(chat.Messages, optimistic)
	chat.Running, chat.Error, chat.Status = true, "", ""
	a.appError, chat.InputDraft = "", ""
	a.persist()
	go func() {
		client, err := a.ensureClient(chat)
		if err == nil {
			a.update(func() { chat.Loading = true })
			ctx, cancel := pi.StartTimeout()
			defer cancel()
			var state pi.SessionState
			err = client.Do(ctx, "get_state", nil, &state)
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
				if requestedModel != nil && (state.Model == nil || requestedModel.Key() != state.Model.Key()) {
					err = client.Do(ctx, "set_model", map[string]any{"provider": requestedModel.Provider, "modelId": requestedModel.ID}, nil)
				}
				if err == nil && chat.thinkingChosen && chat.thinkingLevel != "" {
					err = client.Do(ctx, "set_thinking_level", map[string]any{"level": chat.thinkingLevel}, nil)
				}
			}
			if err == nil {
				err = client.Do(ctx, "prompt", map[string]any{"message": text}, nil)
			}
		}
		if err != nil {
			a.update(func() {
				chat.loadToken++
				chat.clientErr = err
			})
		}
		a.update(func() {
			chat.Loading = false
			if err != nil {
				chat.pendingUserID = ""
				chat.Error, chat.Running = err.Error(), false
				var messages []pi.Message
				for _, message := range chat.Messages {
					if message.ID != localID {
						messages = append(messages, message)
					}
				}
				chat.Messages = messages
				chat.InputDraft = text
				a.persist()
			}
		})
	}()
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
	if chat.client == nil || !chat.Running {
		return
	}
	chat.Status = "Stopping…"
	client := chat.client
	go func() {
		ctx, cancel := pi.StartTimeout()
		defer cancel()
		err := client.Do(ctx, "abort", nil, nil)
		a.update(func() {
			if err != nil {
				chat.Error = err.Error()
			}
			if chat.Running {
				chat.Running, chat.Status, chat.LiveID = false, "", ""
			}
		})
	}()
}

func (a *app) handleEvent(chat *chatState, generation int64, event pi.Event) {
	if generation != chat.generation {
		return
	}
	chat.lastUsed = time.Now()
	switch event.Type {
	case "agent_start", "turn_start":
		chat.Running, chat.Status = true, ""
	case "message_start":
		if event.Message == nil {
			return
		}
		raw := *event.Message
		if raw.Role == "user" && chat.pendingUserID != "" {
			id := chat.pendingUserID
			chat.openMessageID = id
			for i := range chat.Messages {
				if chat.Messages[i].ID == id {
					raw.ID = id
					chat.Messages[i] = raw
				}
			}
			chat.pendingUserID = ""
			a.refreshBranchTreeLater(chat)
		} else {
			id := a.newMessageID(raw.Role)
			if raw.Role == "assistant" {
				id = a.newMessageID("assistant")
				chat.liveAssistantID, chat.LiveID = id, id
			}
			chat.openMessageID = id
			raw.ID = id
			chat.Messages = append(chat.Messages, raw)
		}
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
				if generation == chat.generation && chat.Running && chat.Status == "" && !state.IsStreaming && !state.IsCompacting {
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
	chat.Running, chat.LiveID, chat.Status = false, "", ""
	collapseAllWork(chat)
	a.refreshBranchTreeLater(chat)
	a.bumpSession(chat)
	a.trimChatStates()
}

func (a *app) bumpSession(chat *chatState) {
	if chat.ProjectPath == "" || chat.Path == "" {
		return
	}
	list := a.sessions[chat.ProjectPath]
	for i, session := range list {
		if session.Path == chat.Path {
			if session.Title == "New chat" {
				a.refreshProject(chat.ProjectPath)
				return
			}
			session.Modified = time.Now().UnixMilli()
			list = append([]pi.Session{session}, append(list[:i], list[i+1:]...)...)
			a.sessions[chat.ProjectPath] = list
			a.persist()
			return
		}
	}
	a.refreshProject(chat.ProjectPath)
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
					chat.Running, chat.Loading = true, false
					a.edit = nil
				})
				err = client.Do(ctx, "prompt", map[string]any{"message": text}, nil)
			}
			if err != nil && previousLeaf != "" {
				if _, restoreErr := navigateTreeTarget(ctx, client, previousLeaf); restoreErr == nil {
					if restored, readErr := readChatContext(ctx, client); readErr == nil {
						a.update(func() { a.applyHistory(chat, restored.messages, restored.tree, restored.leaf) })
					}
				}
			}
			a.update(func() {
				chat.BranchBusy = false
				if err != nil {
					chat.pendingUserID = ""
					chat.Running, chat.Error = false, err.Error()
					if a.edit == nil {
						a.edit = &messageEdit{ChatID: edit.ChatID, MessageID: edit.MessageID, Draft: text}
					}
					var messages []pi.Message
					for _, message := range chat.Messages {
						if message.ID != localID {
							messages = append(messages, message)
						}
					}
					chat.Messages = messages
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
			chat.Running, chat.Loading, chat.LiveID = false, false, ""
			chat.pendingUserID, chat.liveAssistantID, chat.openMessageID = "", "", ""
			chat.VisibleCount = pageSize
			a.edit = nil
		})
	}()
}
