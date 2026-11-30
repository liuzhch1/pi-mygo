package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	BranchNavigateCommand = "mygo-navigate-tree"
	BranchForkAtCommand   = "mygo-fork-at"
)

const branchExtensionSource = `export default function piMyGoBranch(pi) {
  pi.registerCommand("` + BranchNavigateCommand + `", {
    description: "Move the session leaf for the Pi desktop client",
    handler: async (args, ctx) => {
      const targetId = String(args || "").trim();
      if (!targetId) throw new Error("Missing target entry id");
      await ctx.navigateTree(targetId, {});
    },
  });
  pi.registerCommand("` + BranchForkAtCommand + `", {
    description: "Fork the session at an entry for the Pi desktop client",
    handler: async (args, ctx) => {
      const targetId = String(args || "").trim();
      if (!targetId) throw new Error("Missing target entry id");
      await ctx.fork(targetId, { position: "at" });
    },
  });
}
`

var extension struct {
	sync.Mutex
	path string
}

func branchExtension() (string, error) {
	extension.Lock()
	defer extension.Unlock()
	if extension.path != "" {
		return extension.path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".pi", "pi-mygo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "branch-extension.mjs")
	current, _ := os.ReadFile(path)
	if string(current) != branchExtensionSource {
		if err := os.WriteFile(path, []byte(branchExtensionSource), 0o600); err != nil {
			return "", err
		}
	}
	extension.path = path
	return path, nil
}

type resolution struct {
	executable string
	path       string
}

var executableResolution struct {
	sync.Mutex
	value *resolution
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0)
}

func absoluteEnv(name string) string {
	value := os.Getenv(name)
	if filepath.IsAbs(value) {
		return value
	}
	return ""
}

func expandConfigPath(value, home string) string {
	value = os.Expand(value, func(name string) string { return os.Getenv(name) })
	if value == "~" {
		return home
	}
	if strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		return filepath.Join(home, value[2:])
	}
	return value
}

func npmPrefix(home string) string {
	if value := absoluteEnv("NPM_CONFIG_PREFIX"); value != "" {
		return value
	}
	data, err := os.ReadFile(filepath.Join(home, ".npmrc"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if strings.TrimSpace(key) == "prefix" {
			value = strings.Trim(strings.TrimSpace(value), `"'`)
			value = expandConfigPath(value, home)
			if filepath.IsAbs(value) {
				return value
			}
		}
	}
	return ""
}

func versionParts(value string) []int {
	parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
	out := make([]int, 0, 3)
	for i := 0; i < 3 && i < len(parts); i++ {
		number, err := strconv.Atoi(parts[i])
		if err != nil {
			return nil
		}
		out = append(out, number)
	}
	return out
}

func versionDirs(root, suffix string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && len(versionParts(entry.Name())) > 0 {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		left, right := versionParts(names[i]), versionParts(names[j])
		for k := 0; k < 3; k++ {
			l, r := 0, 0
			if k < len(left) {
				l = left[k]
			}
			if k < len(right) {
				r = right[k]
			}
			if l != r {
				return l > r
			}
		}
		return names[i] > names[j]
	})
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, filepath.Join(root, name, suffix))
	}
	return out
}

func candidateDirs() []string {
	home, _ := os.UserHomeDir()
	appData := absoluteEnv("APPDATA")
	if appData == "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	localAppData := absoluteEnv("LOCALAPPDATA")
	if localAppData == "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	windows := runtime.GOOS == "windows"
	miseData := absoluteEnv("MISE_DATA_DIR")
	if miseData == "" {
		xdg := absoluteEnv("XDG_DATA_HOME")
		if xdg == "" {
			xdg = localAppData
		}
		miseData = filepath.Join(xdg, "mise")
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	bun := filepath.Join(home, ".bun", "bin")
	if absoluteEnv("BUN_INSTALL") != "" {
		bun = filepath.Join(os.Getenv("BUN_INSTALL"), "bin")
	}
	dirs = append(dirs,
		filepath.Join(home, "bin"), filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".npm", "bin"), bun,
		filepath.Join(home, ".volta", "bin"), filepath.Join(home, ".asdf", "shims"),
		filepath.Join(home, ".local", "share", "mise", "shims"),
		filepath.Join(home, ".local", "share", "pnpm"), filepath.Join(home, "Library", "pnpm"),
		filepath.Join(home, ".cargo", "bin"), filepath.Join(home, ".deno", "bin"),
		"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/local/sbin",
		"/opt/local/bin", "/opt/local/sbin", "/usr/bin", "/bin", "/usr/sbin", "/sbin",
	)
	if windows {
		dirs = append(dirs, filepath.Join(appData, "npm"), filepath.Join(localAppData, "pi"),
			filepath.Join(localAppData, "Volta", "bin"), filepath.Join(localAppData, "pnpm"), filepath.Join(miseData, "shims"))
		if absoluteEnv("VOLTA_HOME") != "" {
			dirs = append(dirs, filepath.Join(os.Getenv("VOLTA_HOME"), "bin"))
		}
		if absoluteEnv("PNPM_HOME") != "" {
			dirs = append(dirs, os.Getenv("PNPM_HOME"))
		}
		dirs = append(dirs, absoluteEnv("NVM_SYMLINK"))
	}
	if prefix := npmPrefix(home); prefix != "" {
		if windows {
			dirs = append(dirs, prefix)
		} else {
			dirs = append(dirs, filepath.Join(prefix, "bin"))
		}
	}
	fnmRoots := []string{absoluteEnv("FNM_DIR"), filepath.Join(home, ".local", "share", "fnm"), filepath.Join(home, "Library", "Application Support", "fnm")}
	if windows {
		fnmRoots = append(fnmRoots, filepath.Join(appData, "fnm"), filepath.Join(home, ".fnm"))
	}
	for _, root := range fnmRoots {
		if root == "" {
			continue
		}
		bin := "bin"
		if windows {
			bin = ""
		}
		dirs = append(dirs, filepath.Join(root, "aliases", "default", bin))
		dirs = append(dirs, versionDirs(filepath.Join(root, "node-versions"), filepath.Join("installation", bin))...)
	}
	nvmRoots := []string{absoluteEnv("NVM_DIR"), filepath.Join(home, ".nvm")}
	if windows {
		nvmRoots = append(nvmRoots, absoluteEnv("NVM_HOME"), filepath.Join(appData, "nvm"))
	}
	for _, root := range nvmRoots {
		if root == "" {
			continue
		}
		if windows {
			dirs = append(dirs, versionDirs(root, "")...)
		} else {
			dirs = append(dirs, versionDirs(filepath.Join(root, "versions", "node"), "bin")...)
		}
	}
	dirs = append(dirs, versionDirs(filepath.Join(home, ".local", "share", "mise", "installs", "node"), "bin")...)
	if windows {
		dirs = append(dirs, versionDirs(filepath.Join(miseData, "installs", "node"), "")...)
	}
	seen := map[string]bool{}
	out := dirs[:0]
	for _, dir := range dirs {
		if dir != "" && !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	return out
}

func resolveExecutable() (*resolution, error) {
	executableResolution.Lock()
	defer executableResolution.Unlock()
	if executableResolution.value != nil {
		return executableResolution.value, nil
	}
	names := []string{"pi"}
	if runtime.GOOS == "windows" {
		names = []string{"pi.exe", "pi.cmd", "pi.bat"}
	}
	dirs := candidateDirs()
	for _, dir := range dirs {
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			if executableFile(candidate) {
				executableResolution.value = &resolution{executable: candidate, path: strings.Join(dirs, string(os.PathListSeparator))}
				return executableResolution.value, nil
			}
		}
	}
	return nil, errors.New("pi was not found; install pi and restart the app")
}

type ClientOptions struct {
	ProjectPath string
	SessionPath string
	NoSession   bool
	OnEvent     func(Event)
	OnExit      func(error)
}

type pendingRequest struct {
	response chan rpcResponse
}

type rpcResponse struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

type Client struct {
	options ClientOptions

	writeMu sync.Mutex
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	pending map[string]pendingRequest
	seq     atomic.Int64
	closed  bool
	exitErr error
	output  []string
}

func NewClient(options ClientOptions) *Client {
	return &Client{options: options, pending: map[string]pendingRequest{}}
}

func (c *Client) Start() error {
	resolved, err := resolveExecutable()
	if err != nil {
		return err
	}
	args := []string{"--mode", "rpc"}
	if c.options.NoSession {
		args = append(args, "--no-session")
	} else {
		if c.options.SessionPath != "" {
			args = append(args, "--session", c.options.SessionPath)
		}
		extension, err := branchExtension()
		if err != nil {
			return err
		}
		args = append(args, "--extension", extension)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(resolved.executable), ".exe") {
		cmd = exec.Command("cmd.exe", append([]string{"/d", "/c", resolved.executable}, args...)...)
	} else {
		cmd = exec.Command(resolved.executable, args...)
	}
	cmd.Dir = c.options.ProjectPath
	cmd.Env = append(os.Environ(), "PATH="+resolved.path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("pi was closed")
	}
	c.cmd, c.stdin = cmd, stdin
	c.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	go c.readStderr(stderr)
	go c.readStdout(stdout)
	return nil
}

func (c *Client) rememberOutput(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	c.mu.Lock()
	c.output = append(c.output, line)
	if len(c.output) > 20 {
		c.output = c.output[len(c.output)-20:]
	}
	c.mu.Unlock()
}

func (c *Client) readStderr(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		c.rememberOutput(scanner.Text())
	}
}

func (c *Client) readStdout(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			c.rememberOutput(line)
			continue
		}
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &header) != nil {
			c.rememberOutput(line)
			continue
		}
		switch header.Type {
		case "response":
			var response rpcResponse
			if json.Unmarshal([]byte(line), &response) != nil {
				continue
			}
			c.mu.Lock()
			pending, found := c.pending[response.ID]
			delete(c.pending, response.ID)
			c.mu.Unlock()
			if found {
				pending.response <- response
			}
		case "extension_ui_request":
			var request struct {
				ID string `json:"id"`
			}
			if json.Unmarshal([]byte(line), &request) == nil && request.ID != "" {
				c.write(map[string]any{"type": "extension_ui_response", "id": request.ID, "cancelled": true})
			}
		default:
			var event Event
			if json.Unmarshal([]byte(line), &event) == nil && c.options.OnEvent != nil {
				c.options.OnEvent(event)
			}
		}
	}
	err := scanner.Err()
	c.mu.Lock()
	cmd := c.cmd
	output := strings.Join(c.output, "\n")
	c.mu.Unlock()
	if cmd != nil {
		if waitErr := cmd.Wait(); waitErr != nil && err == nil {
			err = waitErr
		}
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return
	}
	if err == nil {
		err = errors.New("pi stopped unexpectedly")
	}
	if output != "" {
		err = fmt.Errorf("%w\n%s", err, output)
	}
	c.fail(err)
	if c.options.OnExit != nil {
		c.options.OnExit(err)
	}
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	if c.closed && c.exitErr != nil {
		c.mu.Unlock()
		return
	}
	c.closed, c.exitErr = true, err
	pending := c.pending
	c.pending = map[string]pendingRequest{}
	c.mu.Unlock()
	for _, request := range pending {
		request.response <- rpcResponse{Success: false, Error: err.Error()}
	}
}

func (c *Client) write(value map[string]any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	if c.closed || c.stdin == nil {
		err := c.exitErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("pi is not running")
		}
		return err
	}
	stdin := c.stdin
	c.mu.Unlock()
	_, err = stdin.Write(append(data, '\n'))
	return err
}

func (c *Client) Do(ctx context.Context, command string, arguments map[string]any, result any) error {
	id := fmt.Sprintf("req-%d", c.seq.Add(1))
	response := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.closed {
		err := c.exitErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("pi is not running")
		}
		return err
	}
	c.pending[id] = pendingRequest{response: response}
	c.mu.Unlock()
	request := map[string]any{"id": id, "type": command}
	for key, value := range arguments {
		request[key] = value
	}
	if err := c.write(request); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case reply := <-response:
		if !reply.Success {
			if reply.Error == "" {
				reply.Error = "pi rejected " + command
			}
			return errors.New(reply.Error)
		}
		if result != nil && len(reply.Data) > 0 {
			return json.Unmarshal(reply.Data, result)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Prompt sends text and queues it for the running turn when behavior is
// "steer" or "followUp". pi ignores the behavior when idle, so the race settles
// as a fresh run. Pending queue state arrives as queue_update events.
func (c *Client) Prompt(ctx context.Context, text, behavior string, images []Image) error {
	arguments := map[string]any{"message": text}
	if behavior != "" {
		arguments["streamingBehavior"] = behavior
	}
	if len(images) > 0 {
		arguments["images"] = images
	}
	return c.Do(ctx, "prompt", arguments, nil)
}

// Queue is the pending steering and follow-up text pi holds.
type Queue struct {
	Steering []string `json:"steering"`
	FollowUp []string `json:"followUp"`
}

// ClearQueue drops pending steering and follow-up messages and returns their text.
func (c *Client) ClearQueue(ctx context.Context) (Queue, error) {
	var queue Queue
	err := c.Do(ctx, "clear_queue", nil, &queue)
	return queue, err
}

func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	cmd, stdin := c.cmd, c.stdin
	pending := c.pending
	c.pending = map[string]pendingRequest{}
	c.exitErr = errors.New("pi was closed")
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	for _, request := range pending {
		request.response <- rpcResponse{Success: false, Error: "pi was closed"}
	}
}

func LoadCatalog(ctx context.Context, home string) (Catalog, error) {
	client := NewClient(ClientOptions{ProjectPath: home, NoSession: true})
	if err := client.Start(); err != nil {
		return Catalog{}, err
	}
	defer client.Close()
	var state SessionState
	var available struct {
		Models []Model `json:"models"`
	}
	if err := client.Do(ctx, "get_state", nil, &state); err != nil {
		return Catalog{}, err
	}
	_ = client.Do(ctx, "get_available_models", nil, &available)
	catalog := Catalog{ThinkingLevel: state.ThinkingLevel}
	for _, model := range available.Models {
		if model.Usable() {
			catalog.Models = append(catalog.Models, model)
		}
	}
	if state.Model != nil && state.Model.Usable() {
		model := *state.Model
		catalog.DefaultModel = &model
	} else if len(catalog.Models) > 0 {
		model := catalog.Models[0]
		catalog.DefaultModel = &model
	}
	var thinking struct {
		Levels []string `json:"levels"`
	}
	_ = client.Do(ctx, "get_available_thinking_levels", nil, &thinking)
	for _, level := range thinking.Levels {
		if ValidThinkingLevel(level) {
			catalog.ThinkingLevels = append(catalog.ThinkingLevels, level)
		}
	}
	if len(catalog.ThinkingLevels) == 0 {
		catalog.ThinkingLevels = SupportedThinkingLevels(catalog.DefaultModel)
	}
	return catalog, nil
}

func StartTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}
