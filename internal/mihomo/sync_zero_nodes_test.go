package mihomo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerSyncZeroNodesProtectsExistingState(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, backend)
	installSteppingClock(manager)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	oldState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	oldRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	oldStatus := manager.Status()

	fake.setProxies(map[string]ProxyInfo{}, nil)
	_, err := manager.Sync(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mihomo 返回 0 个节点，已保留现有代理") {
		t.Fatalf("error = %v", err)
	}
	status := manager.Status()
	if !status.Reachable || !strings.Contains(status.LastError, "已保留现有代理") {
		t.Fatalf("status after zero-node guard = %+v", status)
	}
	if status.NodeCount != oldStatus.NodeCount || status.PortsUsed != oldStatus.PortsUsed || status.LastSuccessAt != oldStatus.LastSuccessAt {
		t.Fatalf("status counters cleared on zero-node guard: old=%+v new=%+v", oldStatus, status)
	}
	afterState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	afterRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if string(afterState) != string(oldState) || string(afterRuntime) != string(oldRuntime) {
		t.Fatal("state/runtime modified by zero-node guard")
	}
	if calls, _ := backend.snapshot(); calls != 1 {
		t.Fatalf("backend called on zero-node guard: calls=%d", calls)
	}
	if reloads := fake.snapshot().reloadCalls; reloads != 1 {
		t.Fatalf("reload called on zero-node guard: %d", reloads)
	}
}

func TestManagerSyncZeroNodesUsesBackendCheckerWhenStateMissing(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{}, nil)
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{}
	backend.setHasMihomo(true, nil)
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, backend)
	_, err := manager.Sync(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mihomo 返回 0 个节点，已保留现有代理") {
		t.Fatalf("error = %v", err)
	}
	if calls, _ := backend.snapshot(); calls != 0 {
		t.Fatalf("backend Apply called on zero-node guard: %d", calls)
	}
	if _, statErr := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("state created despite zero-node guard: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, RuntimeConfigName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("runtime created despite zero-node guard: %v", statErr)
	}
	if reloads := fake.snapshot().reloadCalls; reloads != 0 {
		t.Fatalf("reload called on zero-node guard: %d", reloads)
	}

	backend.setHasMihomo(false, errors.New("db read failed"))
	_, err = manager.Sync(context.Background())
	if err == nil || !strings.Contains(err.Error(), "检查现有 mihomo 代理失败") {
		t.Fatalf("checker error = %v", err)
	}
}

func TestManagerSyncZeroNodesAllowedWithoutPreviousProxies(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{}, nil)
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{}
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, backend)
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("zero-node sync without existing proxies: %v", err)
	}
	if res.NodeCount != 0 || res.PortsUsed != 0 || res.Skipped != 0 {
		t.Fatalf("result = %+v", res)
	}
	if calls, nodes := backend.snapshot(); calls != 1 || len(nodes) != 0 {
		t.Fatalf("backend calls=%d nodes=%+v", calls, nodes)
	}
	if reloads := fake.snapshot().reloadCalls; reloads != 1 {
		t.Fatalf("reloadCalls = %d, want 1", reloads)
	}
	state := loadState(statePath(dir), 18101, 4)
	if len(state.PortMap) != 0 {
		t.Fatalf("state after empty sync = %+v", state)
	}
	status := manager.Status()
	if !status.Configured || !status.Reachable || status.NodeCount != 0 || status.LastError != "" {
		t.Fatalf("status = %+v", status)
	}
}
