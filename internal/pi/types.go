package pi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

var ThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

type Model struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Provider         string             `json:"provider"`
	Reasoning        bool               `json:"reasoning"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
}

func (m Model) Key() string { return m.Provider + "/" + m.ID }
func (m Model) Label() string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}
func (m Model) Usable() bool {
	provider, id := strings.ToLower(strings.TrimSpace(m.Provider)), strings.ToLower(strings.TrimSpace(m.ID))
	return provider != "" && id != "" && provider != "unknown" && id != "unknown"
}

func ValidThinkingLevel(value string) bool {
	for _, level := range ThinkingLevels {
		if value == level {
			return true
		}
	}
	return false
}

func SupportedThinkingLevels(model *Model) []string {
	if model == nil {
		return append([]string(nil), ThinkingLevels...)
	}
	if !model.Reasoning {
		return []string{"off"}
	}
	levels := make([]string, 0, len(ThinkingLevels))
	for _, level := range ThinkingLevels {
		mapped, found := model.ThinkingLevelMap[level]
		if found && mapped == nil {
			continue
		}
		if (level == "xhigh" || level == "max") && !found {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}

func ClampThinkingLevel(model *Model, level string) string {
	levels := SupportedThinkingLevels(model)
	for _, candidate := range levels {
		if candidate == level {
			return level
		}
	}
	index, direction := 0, 1
	for i, candidate := range ThinkingLevels {
		if candidate == level {
			index = i
			break
		}
	}
	for direction <= 1 {
		for i := index; i >= 0 && i < len(ThinkingLevels); i += direction {
			for _, candidate := range levels {
				if candidate == ThinkingLevels[i] {
					return candidate
				}
			}
		}
		index, direction = index-1, -1
	}
	if len(levels) > 0 {
		return levels[0]
	}
	return "off"
}

type Project struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type Session struct {
	Path     string  `json:"path"`
	Title    string  `json:"title"`
	Modified int64   `json:"modified"`
	MtimeMS  float64 `json:"mtimeMs,omitempty"`
	Size     int64   `json:"size,omitempty"`
}

type ContentBlock struct {
	Type         string         `json:"type"`
	Text         string         `json:"text,omitempty"`
	Thinking     string         `json:"thinking,omitempty"`
	Data         string         `json:"data,omitempty"`
	MimeType     string         `json:"mimeType,omitempty"`
	ID           string         `json:"id,omitempty"`
	Name         string         `json:"name,omitempty"`
	Arguments    map[string]any `json:"arguments,omitempty"`
	RawArguments string         `json:"-"`
}

type Image struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type Message struct {
	ID           string          `json:"id,omitempty"`
	EntryID      string          `json:"entryId,omitempty"`
	Role         string          `json:"role"`
	Content      []ContentBlock  `json:"-"`
	RawContent   json.RawMessage `json:"-"`
	Timestamp    int64           `json:"timestamp,omitempty"`
	DurationMS   float64         `json:"durationMs,omitempty"`
	Provider     string          `json:"provider,omitempty"`
	Model        string          `json:"model,omitempty"`
	StopReason   string          `json:"stopReason,omitempty"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
	ToolCallID   string          `json:"toolCallId,omitempty"`
	IsError      bool            `json:"isError,omitempty"`
	Display      *bool           `json:"display,omitempty"`
	Summary      string          `json:"summary,omitempty"`
	CustomType   string          `json:"customType,omitempty"`
}

func (m *Message) UnmarshalJSON(data []byte) error {
	type plain Message
	var raw struct {
		plain
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*m = Message(raw.plain)
	m.RawContent = append(json.RawMessage(nil), raw.Content...)
	m.Content = ParseContent(raw.Content)
	return nil
}

func (m Message) MarshalJSON() ([]byte, error) {
	type plain Message
	return json.Marshal(struct {
		plain
		Content any `json:"content"`
	}{plain(m), m.Content})
}

func ParseContent(data []byte) []ContentBlock {
	if len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var text string
	if json.Unmarshal(data, &text) == nil {
		if text == "" {
			return nil
		}
		return []ContentBlock{{Type: "text", Text: text}}
	}
	var blocks []ContentBlock
	if json.Unmarshal(data, &blocks) == nil {
		return blocks
	}
	return nil
}

func (m Message) ThinkingText() string {
	var parts []string
	for _, block := range m.Content {
		if block.Type == "thinking" && block.Thinking != "" {
			parts = append(parts, block.Thinking)
		}
	}
	return strings.Join(parts, "\n\n")
}

func TextOf(m Message) string {
	parts := make([]string, 0, len(m.Content))
	for _, block := range m.Content {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func CleanTitle(value string) string {
	text := strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(text) > 96 {
		runes := []rune(text)
		text = strings.TrimSpace(string(runes[:95])) + "…"
	}
	return text
}

type Entry struct {
	ID               string          `json:"id"`
	ParentID         string          `json:"parentId"`
	Type             string          `json:"type"`
	Role             string          `json:"role,omitempty"`
	Timestamp        any             `json:"timestamp,omitempty"`
	Message          *Message        `json:"message,omitempty"`
	CustomType       string          `json:"customType,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	Display          *bool           `json:"display,omitempty"`
	Summary          string          `json:"summary,omitempty"`
	TokensBefore     float64         `json:"tokensBefore,omitempty"`
	SystemMessage    *Message        `json:"systemMessage,omitempty"`
	FirstKeptEntryID string          `json:"firstKeptEntryId,omitempty"`
	TargetID         string          `json:"targetId,omitempty"`
	Replacement      json.RawMessage `json:"replacement,omitempty"`
	Provider         string          `json:"provider,omitempty"`
	ModelID          string          `json:"modelId,omitempty"`
	ThinkingLevel    string          `json:"thinkingLevel,omitempty"`
}

type TreeNode struct {
	Entry    Entry       `json:"entry"`
	Children []*TreeNode `json:"children"`
}

type BranchNode struct {
	Entry              Entry         `json:"entry"`
	Children           []*BranchNode `json:"children"`
	CompressedEntryIDs []string      `json:"compressedEntryIds,omitempty"`
	Preview            string        `json:"preview,omitempty"`
}

type History struct {
	Messages      []Message
	Model         *Model
	ThinkingLevel string
	Tree          []*TreeNode
	LeafID        string
	MtimeMS       float64
	Size          int64
}

type SessionState struct {
	SessionFile   string `json:"sessionFile,omitempty"`
	SessionName   string `json:"sessionName,omitempty"`
	MessageCount  int    `json:"messageCount,omitempty"`
	Model         *Model `json:"model,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	IsStreaming   bool   `json:"isStreaming,omitempty"`
	IsCompacting  bool   `json:"isCompacting,omitempty"`
	PendingCount  int    `json:"pendingMessageCount,omitempty"`
}

type Catalog struct {
	Models         []Model
	DefaultModel   *Model
	ThinkingLevel  string
	ThinkingLevels []string
}

// ParseStreamingArguments returns the fields available in a streaming tool call.
// In particular, it keeps the received prefix of a string whose closing quote
// has not arrived yet. The finished tool call remains authoritative.
func ParseStreamingArguments(raw string) map[string]any {
	arguments := map[string]any{}
	if json.Unmarshal([]byte(raw), &arguments) == nil && arguments != nil {
		return arguments
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return arguments
	}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			break
		}
		key, ok := token.(string)
		if !ok {
			break
		}
		offset := int(decoder.InputOffset())
		for offset < len(raw) && (raw[offset] == ' ' || raw[offset] == '\t' || raw[offset] == '\r' || raw[offset] == '\n') {
			offset++
		}
		if offset >= len(raw) || raw[offset] != ':' {
			break
		}
		offset++
		for offset < len(raw) && (raw[offset] == ' ' || raw[offset] == '\t' || raw[offset] == '\r' || raw[offset] == '\n') {
			offset++
		}
		if offset < len(raw) && raw[offset] == '"' {
			value, complete := streamingJSONString(raw[offset:])
			if !complete {
				arguments[key] = value
				break
			}
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			break
		}
		arguments[key] = value
	}
	return arguments
}

// streamingJSONString decodes a complete string or its prefix before an
// unfinished escape/closing quote. Its second result reports completion.
func streamingJSONString(raw string) (string, bool) {
	decodePrefix := func(end int) string {
		data := append([]byte(nil), raw[:end]...)
		data = append(data, '"')
		var value string
		_ = json.Unmarshal(data, &value)
		return value
	}
	for index := 1; index < len(raw); index++ {
		switch raw[index] {
		case '"':
			var value string
			if json.Unmarshal([]byte(raw[:index+1]), &value) == nil {
				return value, true
			}
			return decodePrefix(index), false
		case '\\':
			start := index
			index++
			if index >= len(raw) {
				return decodePrefix(start), false
			}
			if raw[index] != 'u' {
				continue
			}
			for digits := 0; digits < 4; digits++ {
				index++
				if index >= len(raw) {
					return decodePrefix(start), false
				}
				char := raw[index]
				if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
					return decodePrefix(start), false
				}
			}
		}
	}
	return decodePrefix(len(raw)), false
}

type AssistantEvent struct {
	Type         string        `json:"type"`
	ContentIndex int           `json:"contentIndex"`
	Delta        string        `json:"delta"`
	Content      string        `json:"content"`
	ID           string        `json:"id"`
	ToolName     string        `json:"toolName"`
	ToolCall     *ContentBlock `json:"toolCall"`
}

type ContentResult struct {
	Content json.RawMessage `json:"content"`
}

func (r ContentResult) Text() string {
	var message Message
	message.Content = ParseContent(r.Content)
	return TextOf(message)
}

type Event struct {
	Type                  string          `json:"type"`
	Message               *Message        `json:"message"`
	AssistantMessageEvent *AssistantEvent `json:"assistantMessageEvent"`
	ToolCallID            string          `json:"toolCallId"`
	ToolName              string          `json:"toolName"`
	Args                  map[string]any  `json:"args"`
	PartialResult         *ContentResult  `json:"partialResult"`
	Result                *ContentResult  `json:"result"`
	IsError               bool            `json:"isError"`
	DurationMS            float64         `json:"durationMs"`
	WillRetry             bool            `json:"willRetry"`
	Model                 *Model          `json:"model"`
	Level                 string          `json:"level"`
	Attempt               int             `json:"attempt"`
	MaxAttempts           int             `json:"maxAttempts"`
	FinalError            string          `json:"finalError"`
	Success               bool            `json:"success"`
	ErrorMessage          string          `json:"errorMessage"`
	Name                  string          `json:"name"`
	Steering              []string        `json:"steering"`
	FollowUp              []string        `json:"followUp"`
}

type ToolRun struct {
	Args       map[string]any
	Running    bool
	Result     string
	IsError    bool
	DurationMS float64
}

func (e Event) Apply(messages []Message, liveID string) []Message {
	if e.AssistantMessageEvent == nil {
		return messages
	}
	for i := range messages {
		if messages[i].ID != liveID {
			continue
		}
		blocks := append([]ContentBlock(nil), messages[i].Content...)
		event := e.AssistantMessageEvent
		index := event.ContentIndex
		if index < 0 || index > len(blocks)+1 {
			return messages
		}
		for len(blocks) <= index {
			blocks = append(blocks, ContentBlock{Type: "text"})
		}
		current := blocks[index]
		switch event.Type {
		case "text_start":
			blocks[index] = ContentBlock{Type: "text"}
		case "text_delta":
			current.Type, current.Text = "text", current.Text+event.Delta
			blocks[index] = current
		case "text_end":
			current.Type, current.Text = "text", event.Content
			blocks[index] = current
		case "thinking_start":
			blocks[index] = ContentBlock{Type: "thinking"}
		case "thinking_delta":
			current.Type, current.Thinking = "thinking", current.Thinking+event.Delta
			blocks[index] = current
		case "thinking_end":
			current.Type, current.Thinking = "thinking", event.Content
			blocks[index] = current
		case "toolcall_start":
			blocks[index] = ContentBlock{Type: "toolCall", ID: event.ID, Name: event.ToolName, Arguments: map[string]any{}}
		case "toolcall_delta":
			current.RawArguments += event.Delta
			current.Arguments = ParseStreamingArguments(current.RawArguments)
			blocks[index] = current
		case "toolcall_end":
			if event.ToolCall != nil {
				blocks[index] = *event.ToolCall
			}
		}
		messages[i].Content = blocks
		break
	}
	return messages
}

func ProjectBranchTree(nodes []*TreeNode) []*BranchNode {
	if len(nodes) == 0 {
		return nil
	}
	roots := map[*TreeNode]bool{}
	keep := map[*TreeNode]bool{}
	stack := append([]*TreeNode(nil), nodes...)
	for _, node := range nodes {
		roots[node] = true
	}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if roots[node] || len(node.Children) != 1 {
			keep[node] = true
		}
		stack = append(stack, node.Children...)
	}
	var project func(*TreeNode, []string, string) *BranchNode
	project = func(source *TreeNode, compressed []string, preview string) *BranchNode {
		result := &BranchNode{Entry: source.Entry, CompressedEntryIDs: compressed, Preview: preview}
		result.Entry.Message = nil
		result.Entry.Role = branchRole(source.Entry)
		for _, sourceChild := range source.Children {
			child := sourceChild
			var skipped []string
			preview := branchPreview(child.Entry)
			for !keep[child] && len(child.Children) == 1 {
				skipped = append(skipped, child.Entry.ID)
				child = child.Children[0]
				if preview == "" {
					preview = branchPreview(child.Entry)
				}
			}
			if keep[child] {
				result.Children = append(result.Children, project(child, skipped, preview))
			}
		}
		return result
	}
	out := make([]*BranchNode, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, project(node, nil, branchPreview(node.Entry)))
	}
	return out
}

func branchRole(entry Entry) string {
	if entry.Message == nil {
		return ""
	}
	if entry.Message.Role == "user" || entry.Message.Role == "assistant" {
		return entry.Message.Role
	}
	return ""
}

func branchPreview(entry Entry) string {
	if entry.Type != "message" || entry.Message == nil || entry.Message.Role == "system" {
		return ""
	}
	text := CleanTitle(TextOf(*entry.Message))
	if text == "" {
		if entry.Message.Role == "assistant" {
			return "[assistant]"
		}
		return "message"
	}
	runes := []rune(text)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return text
}

func HasBranches(nodes []*BranchNode) bool {
	if len(nodes) > 1 {
		return true
	}
	stack := append([]*BranchNode(nil), nodes...)
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if len(node.Children) > 1 {
			return true
		}
		stack = append(stack, node.Children...)
	}
	return false
}

func TreeEntry(nodes []*TreeNode, id string) *Entry {
	stack := append([]*TreeNode(nil), nodes...)
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Entry.ID == id {
			return &node.Entry
		}
		stack = append(stack, node.Children...)
	}
	return nil
}

func BranchLeaves(nodes []*BranchNode) []*BranchNode {
	if len(nodes) > 1 {
		return nodes
	}
	if len(nodes) == 0 {
		return nil
	}
	node := nodes[0]
	for len(node.Children) == 1 {
		node = node.Children[0]
	}
	if len(node.Children) > 1 {
		return node.Children
	}
	return []*BranchNode{node}
}

func NextForkTitle(title string, sessions []Session) string {
	taken := map[string]bool{}
	for _, session := range sessions {
		taken[session.Title] = true
	}
	base := title
	start := 2
	for i := len(title) - 1; i >= 0; i-- {
		if title[i] == '(' {
			var number int
			if _, err := fmt.Sscanf(title[i:], "(%d)", &number); err == nil && strings.HasSuffix(title, ")") {
				base, start = strings.TrimSpace(title[:i]), number+1
			}
			break
		}
	}
	if base == "" {
		base = title
	}
	for i := start; ; i++ {
		candidate := fmt.Sprintf("%s (%d)", base, i)
		if !taken[candidate] {
			return candidate
		}
	}
}

func SortSessions(sessions []Session) {
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Modified > sessions[j].Modified })
}
