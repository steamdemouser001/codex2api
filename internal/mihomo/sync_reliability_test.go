package mihomo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerSyncRequiresAllGroupsLoadedBeforeSkippingReload(t *testing.T) {
	fake := newFakeMihomoServer(t)
	proxies := map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}
	groups := []string{NodeGroupName("i::A"), NodeGroupName("i::B")}
	fake.setProxies(proxies, groups)
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, nil)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	if got := fake.snapshot().reloadCalls; got != 1 {
		t.Fatalf("initial reloadCalls = %d", got)
	}

	// 仅第一个分组在 /proxies 中存在时不得跳过重载。
	fake.setProxies(proxies, []string{groups[0]})
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("partial group Sync: %v", err)
	}
	if !res.Reloaded {
		t.Fatalf("partial group sync should reload: %+v", res)
	}
	if got := fake.snapshot().reloadCalls; got != 2 {
		t.Fatalf("partial group reloadCalls = %d, want 2", got)
	}

	// 全部分组已加载且文件未变时才跳过。
	fake.setProxies(proxies, groups)
	res, err = manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("all groups Sync: %v", err)
	}
	if res.Reloaded {
		t.Fatalf("all groups loaded should skip reload: %+v", res)
	}
	if got := fake.snapshot().reloadCalls; got != 2 {
		t.Fatalf("all groups reloadCalls = %d, want 2", got)
	}
}

func TestManagerSyncBackendFailureCompensatesRuntimeAndState(t *testing.T) {
	fake := newFakeMihomoServer(t)
	proxiesA := map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}
	proxiesAB := map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}
	fake.setProxies(proxiesA, []string{NodeGroupName("i::A")})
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
	oldRuntime, err := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if err != nil {
		t.Fatalf("read old runtime: %v", err)
	}
	oldState, err := os.ReadFile(filepath.Join(dir, StateFileName))
	if err != nil {
		t.Fatalf("read old state: %v", err)
	}
	oldStatus := manager.Status()

	fake.setProxies(proxiesAB, []string{NodeGroupName("i::A"), NodeGroupName("i::B")})
	backend.setFailErr(errors.New("db down"))
	_, err = manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected backend failure")
	}
	if !strings.Contains(err.Error(), "同步代理数据失败") || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("error = %v", err)
	}
	afterRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if string(afterRuntime) != string(oldRuntime) {
		t.Fatalf("runtime not restored after backend failure:\nold=%s\nnew=%s", oldRuntime, afterRuntime)
	}
	afterState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	if string(afterState) != string(oldState) {
		t.Fatalf("state saved on backend failure:\nold=%s\nnew=%s", oldState, afterState)
	}
	if got := fake.snapshot().reloadCalls; got != 3 {
		t.Fatalf("reload calls = %d, want 3 (apply + compensation)", got)
	}
	status := manager.Status()
	if status.LastError == "" || !strings.Contains(status.LastError, "同步代理数据失败") {
		t.Fatalf("last_error = %q", status.LastError)
	}
	if status.LastSuccessAt != oldStatus.LastSuccessAt || status.NodeCount != oldStatus.NodeCount {
		t.Fatalf("status mutated on backend failure: old=%+v new=%+v", oldStatus, status)
	}

	// 恢复 backend 后下一轮同步应重新收敛并写入新状态。
	backend.setFailErr(nil)
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("retry Sync: %v", err)
	}
	if res.NodeCount != 2 || res.PortsUsed != 2 {
		t.Fatalf("retry result = %+v", res)
	}
	newState, err := os.ReadFile(filepath.Join(dir, StateFileName))
	if err != nil {
		t.Fatalf("read new state: %v", err)
	}
	if string(newState) == string(oldState) {
		t.Fatal("state not updated after retry success")
	}
	if status := manager.Status(); status.LastSuccessAt == oldStatus.LastSuccessAt || status.LastError != "" {
		t.Fatalf("status did not converge after retry: old=%+v new=%+v", oldStatus, status)
	}
}

func TestManagerSyncRollbackFailureSetsForceReload(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, nil)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}

	fake.setProxies(map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}, []string{NodeGroupName("i::A"), NodeGroupName("i::B")})
	fake.setFailReload(true, "reload fail")
	writes := 0
	manager.writeRuntimeFile = func(path string, data []byte) error {
		writes++
		if writes == 1 {
			return writeFileAtomic(path, data)
		}
		return errors.New("restore write failed")
	}
	_, err := manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected reload + rollback failure")
	}
	if !strings.Contains(err.Error(), "回滚路由配置失败") || !strings.Contains(err.Error(), "restore write failed") {
		t.Fatalf("error = %v", err)
	}
	if !manager.forceReload {
		t.Fatal("forceReload flag not set after rollback failure")
	}
	state := loadState(statePath(dir), 18101, 4)
	if state.PortMap["i::A"] != 18101 {
		t.Fatalf("old state changed: %+v", state)
	}
	if _, exists := state.PortMap["i::B"]; exists {
		t.Fatalf("new state saved despite rollback failure: %+v", state)
	}

	// 即使 runtime 文件内容已等于期望且分组已加载，forceReload 也必须强制重载。
	manager.writeRuntimeFile = writeFileAtomic
	fake.setFailReload(false, "")
	fake.setGroupsLoaded(true)
	before := fake.snapshot().reloadCalls
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("forced reload Sync: %v", err)
	}
	if !res.Reloaded {
		t.Fatalf("forceReload did not trigger reload: %+v", res)
	}
	if got := fake.snapshot().reloadCalls; got != before+1 {
		t.Fatalf("reloadCalls = %d, want %d", got, before+1)
	}
}

func TestManagerSyncBackendRefreshFailureKeepsNewRuntimeAndState(t *testing.T) {
	fake := newFakeMihomoServer(t)
	proxiesA := map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}
	proxiesAB := map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}
	fake.setProxies(proxiesA, []string{NodeGroupName("i::A")})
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
	oldStatus := manager.Status()

	fake.setProxies(proxiesAB, []string{NodeGroupName("i::A"), NodeGroupName("i::B")})
	backend.setCounts(SyncCounts{Inserted: 1})
	backend.setFailErr(fmt.Errorf("%w%s", ErrBackendRefreshFailed, "pool reload unavailable"))
	res, err := manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected backend refresh failure")
	}
	if !strings.Contains(err.Error(), "mihomo 代理池运行时刷新失败") || !strings.Contains(err.Error(), "pool reload unavailable") {
		t.Fatalf("error = %v", err)
	}
	if res.NodeCount != 2 || res.Inserted != 1 || !res.Reloaded {
		t.Fatalf("partial result = %+v", res)
	}
	runtimeData, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if !strings.Contains(string(runtimeData), ListenerName(18102)) || !strings.Contains(string(runtimeData), NodeGroupName("i::B")) {
		t.Fatalf("runtime rolled back instead of keeping new config:\n%s", runtimeData)
	}
	state := loadState(statePath(dir), 18101, 4)
	if state.PortMap["i::A"] != 18101 || state.PortMap["i::B"] != 18102 {
		t.Fatalf("new state not saved after refresh failure: %+v", state)
	}
	if got := fake.snapshot().reloadCalls; got != 2 {
		t.Fatalf("reload calls = %d, want 2 (no rollback reload)", got)
	}
	status := manager.Status()
	if status.LastError == "" || !strings.Contains(status.LastError, "mihomo 代理池运行时刷新失败") {
		t.Fatalf("last_error = %q", status.LastError)
	}
	if !status.Reachable || status.NodeCount != 2 || status.PortsUsed != 2 || status.LastSuccessAt != oldStatus.LastSuccessAt {
		t.Fatalf("partial status = %+v (old=%+v)", status, oldStatus)
	}

	backend.setFailErr(nil)
	backend.setCounts(SyncCounts{})
	res, err = manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("convergent Sync: %v", err)
	}
	if res.NodeCount != 2 {
		t.Fatalf("convergent result = %+v", res)
	}
	status = manager.Status()
	if status.LastError != "" || status.LastSuccessAt == oldStatus.LastSuccessAt || status.NodeCount != 2 {
		t.Fatalf("status did not converge: %+v", status)
	}
}
