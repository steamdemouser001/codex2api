package mihomo

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// NodeIdentity 记录节点名/来源/类型，用于在 node_key 变化（如 provider 重命名）
// 时按唯一节点名继承旧端口。
type NodeIdentity struct {
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	NodeType string `json:"node_type,omitempty"`
}

// State 是共享目录中的端口分配与节点身份状态。
type State struct {
	PortMap map[string]int        `json:"port_map"`
	Nodes   map[string]NodeIdentity `json:"nodes,omitempty"`
}

func statePath(sharedDir string) string {
	return filepath.Join(sharedDir, StateFileName)
}

func parseNodeIdentityFromKey(key string) NodeIdentity {
	key = strings.TrimSpace(key)
	idx := strings.Index(key, "::")
	if idx < 0 {
		return NodeIdentity{Name: key}
	}
	prefix := strings.TrimSpace(key[:idx])
	name := strings.TrimSpace(key[idx+2:])
	provider := ""
	if strings.HasPrefix(prefix, "p:") {
		provider = strings.TrimSpace(strings.TrimPrefix(prefix, "p:"))
	}
	return NodeIdentity{Name: name, Provider: provider}
}

func loadState(path string, portBase, portCount int) State {
	state := State{
		PortMap: map[string]int{},
		Nodes:   map[string]NodeIdentity{},
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return state
	}
	var decoded State
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return state
	}
	validPort := func(port int) bool {
		return port >= portBase && port < portBase+portCount
	}
	for key, port := range decoded.PortMap {
		key = strings.TrimSpace(key)
		if key == "" || !validPort(port) {
			continue
		}
		state.PortMap[key] = port
		identity := decoded.Nodes[key]
		identity.Name = strings.TrimSpace(identity.Name)
		identity.Provider = strings.TrimSpace(identity.Provider)
		identity.NodeType = strings.TrimSpace(identity.NodeType)
		if identity.Name == "" {
			identity = parseNodeIdentityFromKey(key)
		}
		state.Nodes[key] = identity
	}
	return state
}

func saveState(path string, state State) error {
	if state.PortMap == nil {
		state.PortMap = map[string]int{}
	}
	if len(state.Nodes) == 0 {
		state.Nodes = nil
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data)
}

// remapStatePorts 把旧状态中的端口映射到当前节点：
//   - 新 key 直接命中旧 PortMap 时保留端口；
//   - 新 key 未命中时，仅当旧状态与当前节点中都只有唯一同名节点、且旧 key 已不在当前节点集合中，
//     才继承旧 key 的端口（覆盖 provider 重命名等 key 漂移）；
//   - 同名节点存在多个时保守跳过，交给后续空闲端口分配。
func remapStatePorts(nodes []Node, state State, portBase, portCount int) map[string]int {
	existing := make(map[string]int)
	if len(nodes) == 0 || len(state.PortMap) == 0 {
		return existing
	}
	validPort := func(port int) bool {
		return port >= portBase && port < portBase+portCount
	}
	newKeySet := make(map[string]struct{}, len(nodes))
	newByName := make(map[string][]string)
	for _, node := range nodes {
		newKeySet[node.Key] = struct{}{}
		if port, ok := state.PortMap[node.Key]; ok && validPort(port) {
			existing[node.Key] = port
		}
		name := strings.TrimSpace(node.Name)
		if name != "" {
			newByName[name] = append(newByName[name], node.Key)
		}
	}

	oldByName := make(map[string][]string)
	for key := range state.PortMap {
		identity := state.Nodes[key]
		identity.Name = strings.TrimSpace(identity.Name)
		if identity.Name == "" {
			identity = parseNodeIdentityFromKey(key)
		}
		if identity.Name == "" {
			continue
		}
		oldByName[identity.Name] = append(oldByName[identity.Name], key)
	}

	for _, node := range nodes {
		if _, ok := existing[node.Key]; ok {
			continue
		}
		name := strings.TrimSpace(node.Name)
		if name == "" {
			continue
		}
		if len(newByName[name]) != 1 {
			continue
		}
		oldKeys := oldByName[name]
		if len(oldKeys) != 1 {
			continue
		}
		oldKey := oldKeys[0]
		if _, stillPresent := newKeySet[oldKey]; stillPresent {
			continue
		}
		port := state.PortMap[oldKey]
		if !validPort(port) {
			continue
		}
		if _, taken := existing[node.Key]; taken {
			continue
		}
		existing[node.Key] = port
	}
	return existing
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ComputePortMap 为当前节点计算稳定端口：已存在的有效映射优先保留，
// 新节点按 key 排序分配最低空闲端口；超出端口池的 key 放入 skipped。
func ComputePortMap(keys []string, existing map[string]int, portBase, portCount int) (map[string]int, []string) {
	result := make(map[string]int)
	skipped := make([]string, 0)
	if portCount <= 0 {
		for _, key := range keys {
			if key = strings.TrimSpace(key); key != "" {
				skipped = append(skipped, key)
			}
		}
		return result, skipped
	}

	unique := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, key)
	}
	sort.Strings(unique)

	taken := make(map[int]struct{}, portCount)
	validPort := func(port int) bool {
		return port >= portBase && port < portBase+portCount
	}
	for _, key := range unique {
		port, ok := existing[key]
		if !ok || !validPort(port) {
			continue
		}
		if _, used := taken[port]; used {
			continue
		}
		result[key] = port
		taken[port] = struct{}{}
	}
	for _, key := range unique {
		if _, assigned := result[key]; assigned {
			continue
		}
		allocated := false
		for port := portBase; port < portBase+portCount; port++ {
			if _, used := taken[port]; used {
				continue
			}
			result[key] = port
			taken[port] = struct{}{}
			allocated = true
			break
		}
		if !allocated {
			skipped = append(skipped, key)
		}
	}
	return result, skipped
}

func yamlQuote(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(data)
}

func renderGroupEntries(nodes []Node) []string {
	lines := make([]string, 0, len(nodes)*5)
	for _, node := range nodes {
		lines = append(lines, "  - name: "+yamlQuote(NodeGroupName(node.Key)))
		lines = append(lines, "    type: "+yamlQuote("select"))
		if provider := strings.TrimSpace(node.Provider); provider != "" {
			lines = append(lines, "    use:")
			lines = append(lines, "      - "+yamlQuote(provider))
			lines = append(lines, "    filter: "+yamlQuote("^"+regexEscape(node.Name)+"$"))
		} else {
			lines = append(lines, "    proxies:")
			lines = append(lines, "      - "+yamlQuote(node.Name))
		}
	}
	return lines
}

func renderListenerEntries(nodes []Node) []string {
	lines := make([]string, 0, len(nodes)*5)
	for _, node := range nodes {
		if node.Port <= 0 {
			continue
		}
		lines = append(lines, "  - name: "+yamlQuote(ListenerName(node.Port)))
		lines = append(lines, "    type: "+yamlQuote("http"))
		lines = append(lines, "    listen: "+yamlQuote("0.0.0.0"))
		lines = append(lines, fmt.Sprintf("    port: %d", node.Port))
		lines = append(lines, "    proxy: "+yamlQuote(NodeGroupName(node.Key)))
	}
	return lines
}

func splitYAMLLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func isIndentedLine(line string) bool {
	if line == "" {
		return false
	}
	return line[0] == ' ' || line[0] == '\t'
}

func sectionBounds(lines []string, key string) (int, int, string) {
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `\s*:(.*)$`)
	for idx, line := range lines {
		match := pattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		rest := strings.TrimSpace(match[1])
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return idx, idx + 1, rest
		}
		end := idx + 1
		for end < len(lines) {
			cur := lines[end]
			if cur != "" && !isIndentedLine(cur) && !strings.HasPrefix(cur, "#") {
				break
			}
			end++
		}
		return idx, end, ""
	}
	return -1, -1, ""
}

func insertLines(lines []string, at int, block []string) []string {
	if at < 0 {
		at = 0
	}
	if at > len(lines) {
		at = len(lines)
	}
	out := make([]string, 0, len(lines)+len(block))
	out = append(out, lines[:at]...)
	out = append(out, block...)
	out = append(out, lines[at:]...)
	return out
}

func appendSectionList(text, key string, block []string) (string, error) {
	if len(block) == 0 {
		return text, nil
	}
	lines := splitYAMLLines(text)
	header, end, inline := sectionBounds(lines, key)
	switch {
	case header < 0:
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, key+":")
		lines = append(lines, block...)
	case inline != "":
		switch inline {
		case "[]", "{}", "null", "~":
			lines[header] = key + ":"
			lines = insertLines(lines, header+1, block)
		default:
			return "", fmt.Errorf("基础配置的 %s 不是块列表，无法合并路由配置", key)
		}
	default:
		insertAt := end
		for insertAt > header+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		lines = insertLines(lines, insertAt, block)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// BuildRuntimeConfig 把每节点 select 分组与 HTTP listener 文本级合并进 base 配置。
// 无节点时保持 base 原样（不生成空分组/空监听）。
func BuildRuntimeConfig(baseText string, nodes []Node) (string, error) {
	if baseText != "" && !strings.HasSuffix(baseText, "\n") {
		baseText += "\n"
	}
	text, err := appendSectionList(baseText, "proxy-groups", renderGroupEntries(nodes))
	if err != nil {
		return "", err
	}
	text, err = appendSectionList(text, "listeners", renderListenerEntries(nodes))
	if err != nil {
		return "", err
	}
	return text, nil
}

// readRuntimeConfig 读取现有 runtime 文件；不存在返回空串与 false。
func readRuntimeConfig(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(data), true, nil
}
