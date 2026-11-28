package pi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const SupportedSessionVersion = 3
const historyToolResultLimit = 2000

func SessionVersionRoot() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".pi", "agent", "sessions")
	}
	return filepath.Join(".pi", "agent", "sessions")
}

func projectSessionDir(projectPath string) string {
	trimmed := strings.TrimRight(projectPath, `/\`)
	flat := strings.TrimLeft(trimmed, `/\`)
	flat = strings.NewReplacer(`\`, "-", "/", "-", ":", "-").Replace(flat)
	return filepath.Join(SessionVersionRoot(), "--"+flat+"--")
}

func CanonicalProjectPath(value string) string {
	if value == "" {
		return ""
	}
	if absolute, err := filepath.Abs(value); err == nil {
		value = absolute
	}
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		value = resolved
	}
	return strings.TrimRight(value, `/\`)
}

func ProjectFromPath(value string) Project {
	value = CanonicalProjectPath(value)
	trimmed := strings.TrimRight(value, `/\`)
	name := filepath.Base(trimmed)
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = value
	}
	if name == "" {
		name = "Project"
	}
	return Project{Path: value, Name: name}
}

func records(data []byte) []json.RawMessage {
	var out []json.RawMessage
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var value map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &value) == nil && value != nil {
			out = append(out, json.RawMessage(line))
		}
	}
	return out
}

func readSession(path string, info fs.FileInfo) (*Session, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	isSession := false
	var name, firstMessage string
	for scanner.Scan() {
		var header struct {
			Type    string `json:"type"`
			Name    string `json:"name"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &header) != nil {
			continue
		}
		switch header.Type {
		case "session":
			isSession = true
		case "session_info":
			name = strings.TrimSpace(header.Name)
		case "message":
			if firstMessage == "" && header.Message.Role == "user" {
				var message Message
				message.Content = ParseContent(header.Message.Content)
				firstMessage = CleanTitle(TextOf(message))
			}
		}
	}
	if !isSession {
		return nil, nil
	}
	title := name
	if title == "" {
		title = firstMessage
	}
	if title == "" {
		title = "New chat"
	}
	return &Session{Path: path, Title: CleanTitle(title), Modified: info.ModTime().UnixMilli(), MtimeMS: float64(info.ModTime().UnixNano()) / 1e6, Size: info.Size()}, nil
}

type scannedSession struct {
	mtimeMS float64
	size    int64
	session *Session
}

var scanCache = struct {
	sync.RWMutex
	items map[string]scannedSession
}{items: map[string]scannedSession{}}

func cachedSession(path string, info fs.FileInfo) (*Session, error) {
	mtime := float64(info.ModTime().UnixNano()) / 1e6
	scanCache.RLock()
	cached, found := scanCache.items[path]
	scanCache.RUnlock()
	if found && cached.mtimeMS == mtime && cached.size == info.Size() {
		if cached.session == nil {
			return nil, nil
		}
		copy := *cached.session
		return &copy, nil
	}
	session, err := readSession(path, info)
	if err != nil {
		return nil, err
	}
	scanCache.Lock()
	if len(scanCache.items) > 512 {
		clear(scanCache.items)
	}
	scanCache.items[path] = scannedSession{mtimeMS: mtime, size: info.Size(), session: session}
	scanCache.Unlock()
	if session == nil {
		return nil, nil
	}
	copy := *session
	return &copy, nil
}

func SeedSessionCache(sessions map[string][]Session) {
	scanCache.Lock()
	defer scanCache.Unlock()
	for _, list := range sessions {
		for _, session := range list {
			if session.MtimeMS == 0 || session.Size == 0 {
				continue
			}
			copy := session
			scanCache.items[session.Path] = scannedSession{mtimeMS: session.MtimeMS, size: session.Size, session: &copy}
		}
	}
}

func ScanProjectSessions(projectPath string) ([]Session, error) {
	entries, err := os.ReadDir(projectSessionDir(projectPath))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(projectSessionDir(projectPath), entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		session, err := cachedSession(path, info)
		if err == nil && session != nil {
			out = append(out, *session)
		}
	}
	SortSessions(out)
	return out, nil
}

func ScanAllProjects(projects []Project) map[string][]Session {
	out := make(map[string][]Session, len(projects))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, project := range projects {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sessions, _ := ScanProjectSessions(project.Path)
			mu.Lock()
			out[project.Path] = sessions
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func DiscoverProjects(limit int) []Project {
	entries, err := os.ReadDir(SessionVersionRoot())
	if err != nil {
		return nil
	}
	type foundProject struct {
		project  Project
		modified int64
	}
	var found []foundProject
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(SessionVersionRoot(), entry.Name()))
		if err != nil {
			continue
		}
		type candidate struct {
			path     string
			modified int64
		}
		var candidates []candidate
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
				continue
			}
			info, err := file.Info()
			if err == nil {
				candidates = append(candidates, candidate{path: filepath.Join(SessionVersionRoot(), entry.Name(), file.Name()), modified: info.ModTime().UnixMilli()})
			}
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].modified > candidates[j].modified })
		for _, candidate := range candidates {
			cwd, ok := sessionCWD(candidate.path)
			if ok {
				found = append(found, foundProject{project: ProjectFromPath(cwd), modified: candidate.modified})
				break
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].modified > found[j].modified })
	seen := map[string]bool{}
	out := make([]Project, 0, limit)
	for _, item := range found {
		if seen[item.project.Path] {
			continue
		}
		seen[item.project.Path] = true
		out = append(out, item.project)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func sessionCWD(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var header struct {
			Type string `json:"type"`
			CWD  string `json:"cwd"`
		}
		if json.Unmarshal(scanner.Bytes(), &header) == nil && header.Type == "session" && header.CWD != "" {
			return header.CWD, true
		}
	}
	return "", false
}

func entryMessages(entry Entry) []Message {
	switch entry.Type {
	case "message":
		if entry.Message != nil {
			return []Message{*entry.Message}
		}
	case "custom_message":
		return []Message{{Role: "custom", CustomType: entry.CustomType, Content: ParseContent(entry.Content), Display: entry.Display}}
	case "branch_summary":
		return []Message{{Role: "branchSummary", Summary: entry.Summary}}
	case "compaction":
		messages := []Message{{Role: "compactionSummary", Summary: entry.Summary}}
		if entry.SystemMessage != nil {
			return append([]Message{*entry.SystemMessage}, messages...)
		}
		return messages
	}
	return nil
}

func trimmedMessage(message Message) Message {
	for i := range message.Content {
		block := &message.Content[i]
		if message.Role == "toolResult" && block.Type == "text" && len(block.Text) > historyToolResultLimit {
			block.Text = block.Text[:historyToolResultLimit] + "…"
		}
	}
	return message
}

func LoadSessionHistory(path string) (History, error) {
	info, err := os.Stat(path)
	if err != nil {
		return History{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return History{}, err
	}
	lines := records(data)
	result := History{MtimeMS: float64(info.ModTime().UnixNano()) / 1e6, Size: info.Size()}
	if len(lines) == 0 {
		if len(strings.TrimSpace(string(data))) > 0 {
			return result, fmt.Errorf("not a pi session file")
		}
		return result, nil
	}
	var entries []Entry
	var header struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
	}
	foundHeader := false
	for _, raw := range lines {
		var kind struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &kind) != nil {
			continue
		}
		if kind.Type == "session" && !foundHeader {
			if err := json.Unmarshal(raw, &header); err == nil {
				foundHeader = true
			}
			continue
		}
		var entry Entry
		if json.Unmarshal(raw, &entry) == nil {
			entries = append(entries, entry)
		}
	}
	if !foundHeader {
		return result, fmt.Errorf("not a pi session file")
	}
	if header.Version == 0 {
		header.Version = 1
	}
	if header.Version != SupportedSessionVersion {
		return result, fmt.Errorf("unsupported pi session version %d; this build reads %d", header.Version, SupportedSessionVersion)
	}
	result.Tree, result.LeafID = buildTree(entries)
	byID := map[string]Entry{}
	for _, entry := range entries {
		if entry.ID != "" {
			byID[entry.ID] = entry
		}
	}
	var pathEntries []Entry
	visited := map[string]bool{}
	if len(entries) > 0 {
		current := entries[len(entries)-1]
		for {
			pathEntries = append(pathEntries, current)
			if current.ID != "" {
				if visited[current.ID] {
					break
				}
				visited[current.ID] = true
			}
			if current.ParentID == "" {
				break
			}
			parent, found := byID[current.ParentID]
			if !found {
				break
			}
			current = parent
		}
	}
	for i, j := 0, len(pathEntries)-1; i < j; i, j = i+1, j-1 {
		pathEntries[i], pathEntries[j] = pathEntries[j], pathEntries[i]
	}
	compaction := -1
	for i, entry := range pathEntries {
		if entry.Type == "compaction" {
			compaction = i
		}
	}
	contextEntries := pathEntries
	if compaction >= 0 {
		kept := []Entry{pathEntries[compaction]}
		foundFirstKept := false
		for i := 0; i < compaction; i++ {
			entry := pathEntries[i]
			if entry.ID == pathEntries[compaction].FirstKeptEntryID {
				foundFirstKept = true
			}
			if foundFirstKept && !(entry.Type == "message" && entry.Message != nil && entry.Message.Role == "system") {
				kept = append(kept, entry)
			}
		}
		contextEntries = append(kept, pathEntries[compaction+1:]...)
	}
	edits := map[string]json.RawMessage{}
	for _, entry := range contextEntries {
		if entry.Type == "context_edit" && entry.TargetID != "" {
			edits[entry.TargetID] = entry.Replacement
		}
	}
	for index, entry := range contextEntries {
		if entry.Type == "compaction" && index > 0 {
			continue
		}
		messages := entryMessages(entry)
		if replacement, found := edits[entry.ID]; found {
			messages = applyContextEdit(messages, replacement)
		}
		for _, message := range messages {
			message.ID = fmt.Sprintf("history-%d-%d", len(result.Messages), message.Timestamp)
			message.EntryID = entry.ID
			result.Messages = append(result.Messages, trimmedMessage(message))
		}
	}
	for _, entry := range pathEntries {
		switch entry.Type {
		case "thinking_level_change":
			if ValidThinkingLevel(entry.ThinkingLevel) {
				result.ThinkingLevel = entry.ThinkingLevel
			}
		case "model_change":
			if entry.Provider != "" && entry.ModelID != "" {
				result.Model = &Model{Provider: entry.Provider, ID: entry.ModelID}
			}
		case "message":
			if entry.Message != nil && entry.Message.Role == "assistant" && entry.Message.Provider != "" && entry.Message.Model != "" {
				result.Model = &Model{Provider: entry.Message.Provider, ID: entry.Message.Model}
			}
		}
	}
	return result, nil
}

func applyContextEdit(messages []Message, replacement json.RawMessage) []Message {
	if string(replacement) == "null" {
		return nil
	}
	var edit struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(replacement, &edit) != nil || edit.Content == nil {
		return messages
	}
	content := ParseContent(edit.Content)
	for i := range messages {
		role := messages[i].Role
		if role == "user" || role == "assistant" || role == "toolResult" || role == "custom" {
			messages[i].Content = content
		}
	}
	return messages
}

func buildTree(entries []Entry) ([]*TreeNode, string) {
	nodes := map[string]*TreeNode{}
	ordered := make([]*TreeNode, 0, len(entries))
	for _, entry := range entries {
		if entry.ID == "" {
			continue
		}
		node := &TreeNode{Entry: entry}
		nodes[entry.ID] = node
		ordered = append(ordered, node)
	}
	var roots []*TreeNode
	for _, node := range ordered {
		if parent := nodes[node.Entry.ParentID]; parent != nil {
			parent.Children = append(parent.Children, node)
		} else {
			roots = append(roots, node)
		}
	}
	leaf := ""
	if len(entries) > 0 {
		leaf = entries[len(entries)-1].ID
	}
	return roots, leaf
}

func ReadGitBranch(projectPath string) string {
	dir := projectPath
	var gitDir string
	for {
		candidate := filepath.Join(dir, ".git")
		if _, err := os.Stat(candidate); err == nil {
			data, err := os.ReadFile(candidate)
			if err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					if value, found := strings.CutPrefix(line, "gitdir:"); found {
						gitDir = filepath.Join(dir, strings.TrimSpace(value))
						break
					}
				}
			}
			if gitDir == "" {
				gitDir = candidate
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if branch, found := strings.CutPrefix(strings.TrimSpace(line), "ref: refs/heads/"); found {
			return strings.TrimSpace(branch)
		}
	}
	return ""
}

func TimeLabel(milliseconds int64) string {
	if milliseconds <= 0 {
		return ""
	}
	date := time.UnixMilli(milliseconds)
	now := time.Now()
	timeLabel := date.Format("3:04 PM")
	y1, m1, d1 := date.Date()
	y2, m2, d2 := now.Date()
	days := int(time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location()).Sub(time.Date(y1, m1, d1, 0, 0, 0, 0, date.Location())).Hours() / 24)
	if days <= 0 {
		return timeLabel
	}
	if days < 7 {
		return date.Format("Monday ") + timeLabel
	}
	if date.Year() == now.Year() {
		return date.Format("Jan 2, ") + timeLabel
	}
	return date.Format("Jan 2, 2006, ") + timeLabel
}
