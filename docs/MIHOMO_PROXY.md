# 专用 mihomo 代理池节点源

Codex2API 可以对接一个**专用 mihomo 容器**（`codex-mihomo`），把订阅节点自动同步为托管代理池中的普通代理行。每个节点获得稳定的本地 HTTP 出口端口，代理池的绑定、测速、风险评分、自动均衡与故障隔离继续沿用现有实现。

该功能默认关闭：未设置 `CODEX_MIHOMO_API_URL` 时不会启动后台同步，也不会改变现有手动代理的使用方式。

## 目录

- [架构与拓扑](#架构与拓扑)
- [环境变量](#环境变量)
- [部署步骤](#部署步骤)
- [同步语义](#同步语义)
- [与现有代理功能的关系](#与现有代理功能的关系)
- [故障排查](#故障排查)
- [回滚方式](#回滚方式)

---

## 架构与拓扑

```text
宿主机 ./mihomo（共享配置目录）
├── config.yaml                    # 运维维护：订阅/节点、external-controller、secret
├── codex2api-runtime.yaml         # codex2api 生成：基础配置 + c2a 分组与 listener
├── codex2api-mihomo-state.json    # codex2api 维护：node key → 端口映射与节点身份
└── proxies/…                      # mihomo proxy-providers 缓存（可选）

codex2api 容器                          mihomo 容器（codex-mihomo）
/app/mihomo  ── 共享目录 ── /root/.config/mihomo
   │                                        ▲
   │  GET /version、/providers/proxies、    │ external-controller
   │  /proxies；PUT /configs?force=true     │ 0.0.0.0:19091（仅 compose 网络内）
   └────────────── HTTP 19091 ──────────────┘
   │
   └── 账号请求 → http://mihomo:18101 … 18228（HTTP listener，仅 compose 网络内）
```

- **共享目录**：宿主机 `./mihomo` 同时挂载到 codex2api 的 `/app/mihomo`（`CODEX_MIHOMO_SHARED_DIR`）与 mihomo 的 `/root/.config/mihomo`（`command: ["-d", "/root/.config/mihomo"]`）。codex2api 读取其中的 `config.yaml`，写入同目录的 runtime 与状态文件；mihomo 从同一目录加载配置和订阅缓存。
- **控制接口**：mihomo 的 `external-controller` 监听在容器网络内的 `0.0.0.0:19091`（写死在共享 `config.yaml` 中），codex2api 通过 compose 服务名访问 `http://mihomo:19091`。无需把 `19091` 发布到宿主机。
- **节点 → 分组 → listener → 代理 URL**：
  1. 从 mihomo API 的 `/providers/proxies`（订阅源）与 `/proxies`（内联节点）提取真实节点。节点 key 形如 `p:<provider>::<name>`（provider 节点）或 `i::<name>`（内联节点）。
  2. 为每个节点生成一个 `type: select` 分组，名称为 `c2a-n-<sha1(key) 前 10 位十六进制>`。provider 节点使用 `use: [<provider>]` 加 `filter: "^<转义后的节点名>$"` 精确匹配；内联节点使用 `proxies: [<节点名>]`。
  3. 为每个节点分配端口池中的一个端口，生成一个 HTTP listener：名称 `c2a-slot-<port>`，`type: http`，`listen: 0.0.0.0`，`port: <port>`，`proxy: <对应 select 分组>`。
  4. 代理行 URL 为 `http://<CODEX_MIHOMO_PROXY_HOST>:<port>`；该主机名显式设置时优先使用，否则由 `CODEX_MIHOMO_API_URL` 的主机名推导，仍为空时回退 `mihomo`，overlay 默认即 `http://mihomo:<port>`。
- **runtime 配置**：codex2api 不会改写 `config.yaml`。它把每节点的 `proxy-groups` 与 `listeners` 文本级合并进 `config.yaml` 的内容，原子写入 `codex2api-runtime.yaml`，再调用 `PUT /configs?force=true`（`path` 为容器内 `codex2api-runtime.yaml` 路径）让 mihomo 重载。`config.yaml` 原有的其他分组、规则和监听器保持不变。

---

## 环境变量

所有变量在进程启动时由 `internal/mihomo.ConfigFromEnv` 读取一次，修改后需重启 codex2api 容器。数值变量（`PORT_BASE`、`PORT_COUNT`、`SYNC_INTERVAL_SECONDS`）为空、非整数或 `<= 0` 时静默回退默认值；`API_URL` 为空表示未配置、同步完全关闭（不启动后台任务）。

| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `CODEX_MIHOMO_API_URL` | 否 | 空（未配置） | mihomo `external-controller` 地址，如 `http://mihomo:19091`。尾部 `/` 会被去掉。为空时不启用同步，状态接口返回 `configured: false` |
| `CODEX_MIHOMO_SECRET` | 否 | 空 | mihomo API 的 Bearer secret。显式设置时优先使用；留空时每次请求从 `${CODEX_MIHOMO_SHARED_DIR}/config.yaml` 顶层 `secret` 读取（支持单引号、双引号与行尾注释）。状态/同步响应不返回该值，错误文本中的 secret 会被替换为 `****` |
| `CODEX_MIHOMO_SHARED_DIR` | 否 | `/app/mihomo` | codex2api 容器内看到的共享配置目录，用于读取 `config.yaml`、写入 `codex2api-runtime.yaml` 和 `codex2api-mihomo-state.json` |
| `CODEX_MIHOMO_REMOTE_CONFIG_DIR` | 否 | `/root/.config/mihomo` | mihomo 容器内的配置目录；重载时传给 mihomo 的路径为 `<该目录>/codex2api-runtime.yaml`。尾部 `/` 会被去掉 |
| `CODEX_MIHOMO_PROXY_HOST` | 否 | 未设置（由 `API_URL` 主机名推导，回退 `mihomo`） | 写入代理行 URL 的主机名。显式设置优先；未设置时取 `CODEX_MIHOMO_API_URL` 的 hostname（如 `http://mihomo:19091` → `mihomo`、`http://[::1]:19091` → `::1`，IPv6 写入 URL 时自动加方括号）；`API_URL` 为空或无法解析出主机名时回退 `mihomo` |
| `CODEX_MIHOMO_PORT_BASE` | 否 | `18101` | HTTP listener 端口池起始端口（含） |
| `CODEX_MIHOMO_PORT_COUNT` | 否 | `128` | 端口池大小；可用端口为 `[PORT_BASE, PORT_BASE + PORT_COUNT)` |
| `CODEX_MIHOMO_SYNC_INTERVAL_SECONDS` | 否 | `15` | 后台周期同步间隔（秒）；启动后立即执行一次，之后按该间隔运行 |

**secret 安全注意：**

- 不要把真实订阅 URL、`secret` 或密码写入代码、文档、镜像或提交记录；`./mihomo/config.yaml` 属于本地运行配置，请自行排除在版本控制之外。
- 管理页面的「Mihomo 节点源」面板与 `GET /api/admin/mihomo/status` 只展示配置状态、连接状态、版本、计数、时间与脱敏后的错误信息，不返回 secret。
- mihomo 容器运行在 compose 默认网络内；`external-controller: 0.0.0.0:19091` 和 listener 端口（默认 `18101` 起）**不要**通过 `ports` 发布到宿主机或公网。

---

## 部署步骤

以下步骤基于仓库的 SQLite compose：`docker-compose.sqlite.yml` 为主文件，`docker-compose.mihomo.yml` 为可选 overlay。overlay 会为 `codex2api` 追加环境变量、`./mihomo:/app/mihomo` 挂载与 `depends_on: [mihomo]`，新增 `mihomo` 服务（容器名 `codex-mihomo`，`restart: unless-stopped`），并保留原有的 `sqlite-data:/data`、`./logs:/app/logs` 和端口绑定。

### 1. 准备共享 `config.yaml`

创建宿主机目录 `./mihomo`（与 compose 文件同级），把已有的 mihomo/订阅工具配置复制进去，或新建一个可用的基础配置。必须包含：

```yaml
# 仅示意，请替换为真实订阅信息并妥善保管；不要提交到仓库
external-controller: 0.0.0.0:19091
secret: "<随机生成的长密钥>"

# 订阅源（proxy-providers）或内联节点（proxies）至少提供其一
proxy-providers:
  sub:
    type: http
    url: "<你的订阅地址>"
    interval: 3600
    path: ./proxies/sub.yaml
    health-check:
      enable: true
      url: https://www.gstatic.com/generate_204
      interval: 300

# 也可以使用内联节点：
# proxies:
#   - name: "示例节点"
#     type: vless
#     server: example.com
#     port: 443
#     uuid: "<uuid>"
#     tls: true
#     network: ws
#     ws-opts:
#       path: /path

# 可选：基础分组、规则等保持原样即可；codex2api 只在末尾追加 c2a 分组与 listener
```

注意事项：

- `external-controller` 必须是 `0.0.0.0:19091`（或至少监听容器网卡地址）；若绑定 `127.0.0.1`，codex2api 容器无法访问。
- `secret` 与 codex2api 使用的密钥必须一致：未设置 `CODEX_MIHOMO_SECRET` 时自动读取 `config.yaml` 顶层 `secret`；如果显式设置了 `CODEX_MIHOMO_SECRET`，以环境变量为准。
- `proxy-providers` 的本地缓存路径（如 `./proxies/sub.yaml`）落在 `/root/.config/mihomo` 内，即共享目录，容器重建后无需重新拉取。
- 基础配置的 `proxy-groups`、`listeners` 若存在，必须是块列表写法（或空值 `[]`、`{}`、`null`、`~`）；`proxy-groups: not-a-list` 这类行内标量会导致生成 runtime 配置失败。
- 基础配置中已有的 listener / 入站端口不要与默认端口池 `18101–18228` 冲突。

### 2. 权限

codex2api 需要对 `./mihomo` 目录有读权限（读取 `config.yaml`）和写权限（原子写入 `codex2api-runtime.yaml` 与 `codex2api-mihomo-state.json`；临时文件与目标文件在同一目录，需要目录可写以完成重命名）。默认 compose 中两个容器均以 root 运行；如改为非 root 用户或使用只读挂载，请确保该目录可写。

### 3. 启动

```bash
# 首次会同时拉取 mihomo 镜像
docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml pull
docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml up -d
```

overlay 中已固定：

```yaml
CODEX_MIHOMO_API_URL: http://mihomo:19091
CODEX_MIHOMO_SHARED_DIR: /app/mihomo
CODEX_MIHOMO_PROXY_HOST: mihomo
```

其余变量（如 `CODEX_MIHOMO_SECRET`、`CODEX_MIHOMO_PORT_COUNT`）可写入 `.env`，由 `codex2api` 的 `env_file: .env` 传入；不要直接修改 overlay 写死项。`mihomo` 服务不需要发布端口。

### 4. 验证

- 查看容器状态与日志：

  ```bash
  docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml ps
  docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml logs -f mihomo
  docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml logs -f codex2api
  ```

- 打开管理后台的「代理池」页：顶部「Mihomo 节点源」面板应显示「已配置」「已连接」（可稍等首次同步），并展示版本、节点数、端口占用、最近同步尝试/成功时间与最近错误；点击「立即同步」可手动触发。
- 调用管理接口（`X-Admin-Key` 为管理密钥）：

  ```bash
  curl -H "X-Admin-Key: <管理密钥>" http://127.0.0.1:8080/api/admin/mihomo/status
  curl -X POST -H "X-Admin-Key: <管理密钥>" http://127.0.0.1:8080/api/admin/mihomo/sync
  ```

- 节点同步成功后，代理池列表会出现带 `Mihomo` 来源标记的代理行，URL 形如 `http://mihomo:18101`，并显示 provider 与节点类型；之后即可按现有流程绑定账号、测速、风险评分与自动均衡。字段与接口细节见 [API.md](API.md#代理池管理)。

---

## 同步语义

### 触发与周期

- 设置 `CODEX_MIHOMO_API_URL` 后，codex2api 启动即异步执行一次完整同步，之后每 `CODEX_MIHOMO_SYNC_INTERVAL_SECONDS` 秒（默认 15 秒）执行一次；未配置时不会创建后台任务。
- 管理页「立即同步」或 `POST /api/admin/mihomo/sync` 可随时触发；同步由互斥锁串行执行，手动请求超时 90 秒。

### 节点提取与过滤

- 读取 `/providers/proxies` 与 `/proxies`（15 秒超时）；`/version`（3 秒超时）用于确认可达并记录版本。
- 跳过 `vehicleType` 为 `Compatible` 的伪 provider（mihomo 为内联代理/分组生成的伪来源），避免重复导入。
- 过滤控制类型（`Direct`、`Reject`、`RejectDrop`、`Compatible`、`Pass`、`Selector`、`URLTest`、`Fallback`、`LoadBalance`、`Relay` 等）与控制名（`DIRECT`、`REJECT`、`REJECT-DROP`、`PASS`、`PASS-RULE`、`COMPATIBLE`、`GLOBAL`）。
- provider 节点 key 为 `p:<provider>::<name>`，内联节点 key 为 `i::<name>`；与某个 provider 节点同名的内联节点不会重复导入。节点类型会归一化为显示名（如 `shadowsocks`/`ss` → `SS`、`vmess` → `VMess`、`vless` → `VLESS`、`trojan` → `Trojan`、`hysteria2` → `Hysteria2`、`wireguard` → `WireGuard`、`socks5` → `SOCKS5`、`http` → `HTTP` 等），未知类型保留原值。
- 结果按节点 key 排序，保证分配顺序稳定。

### 稳定端口分配

- 端口映射与节点身份保存在 `${CODEX_MIHOMO_SHARED_DIR}/codex2api-mihomo-state.json`：`port_map` 为 node key → port，`nodes` 为 node key → `{name, provider, node_type}`。加载时只接受仍在 `[PORT_BASE, PORT_BASE + PORT_COUNT)` 内的有效端口；缺失身份时按旧 key 格式（`p:<provider>::<name>` / `i::<name>`）补全节点名。
- 当前节点的 node key 直接命中有效旧映射时保留端口。
- node key 变化（例如 provider 重命名）时按**唯一节点名**重映射继承旧端口：只有当前节点中该名称唯一、旧状态中该名称唯一，且旧 key 已不在当前节点集合中时才继承；任一侧出现同名多个节点都会保守跳过继承。节点顺序变化不改变 key，端口按 key 直接保留。
- 未继承或新出现的节点按 key 排序依次分配最低空闲端口；消失节点释放的端口会被回收复用；同一端口冲突时保留排序靠前的有效映射。
- 节点数超过端口池容量时，先按上述顺序占满端口，剩余节点计入 `skipped`，不生成分组/listener，也不写入代理表。默认容量 128 个端口（`18101–18228`）；节点更多时调大 `CODEX_MIHOMO_PORT_COUNT` 并确保新端口不与基础配置冲突。
- 状态文件丢失时无法按身份继承：系统按 key 排序重新分配端口并持久化新状态，不会因旧 URL 被占用而永久跳过节点；数据库侧的两阶段 URL 搬迁保证账号绑定跟随正确节点。

### runtime 生成与重载

- 每次同步读取共享 `config.yaml`，要求文件存在且非空；缺失、为空或 `proxy-groups`/`listeners` 结构无法合并时，同步失败并记录错误，不修改现有数据。
- 生成的 `codex2api-runtime.yaml` 先比较旧文件：只有文件内容完全一致且未被标记强制重载时才可能跳过重载——无节点时直接跳过；有节点时还会查询 `/proxies`，要求当前**全部活跃节点**的 `c2a-n-*` 分组都已存在。任一预期分组缺失（例如 mihomo 重启或部分分组丢失）都会重新写入并重载。
- 回滚或补偿恢复失败会置位强制重载标记：下一次同步即使 runtime 文件内容已等于期望、分组也已加载，也会强制写入并重载；重载成功后清除该标记。
- 需要更新时原子写入 runtime 文件并调用 `PUT /configs?force=true`（超时 25 秒）。重载失败时会恢复旧 runtime 文件（首次生成则删除新文件），**不保存新的端口状态、不更新数据库**；若恢复旧 runtime 文件本身也失败，不会静默忽略，而是保留强制重载标记并在错误中附带 `回滚路由配置失败`（下一次同步强制重载收敛）。
- 正常顺序为：重载 runtime → 通过数据库/运行时 backend 更新代理表与运行时代理池 → 保存新的端口与节点身份状态。

### 零节点保护

- mihomo API 可达但提取结果为 0 个节点时，若状态文件已有有效端口/节点记录，或数据库已有 `source='mihomo'` 代理行（状态丢失时由数据库检查兜底），本次同步直接失败：`reachable=true`，`last_error` 为 `mihomo 返回 0 个节点，已保留现有代理`。
- 触发保护时**不写入或重载 runtime、不调用数据库同步 backend、不退役/不解绑现有代理、不保存状态**；`node_count`、`ports_used`、`last_success_at` 保持上次成功值，现有代理行与账号绑定完整保留。检查数据库是否已有 mihomo 行失败时同样不修改任何数据，错误为 `检查现有 mihomo 代理失败: ...`。
- 仅在既无状态记录也无 mihomo 代理行时（首次启动或此前确为空）允许 0 节点同步，此时可写入/重载基础配置并保存空状态。手动代理行不触发该保护。

### mihomo API 不可达

- `/version`、`/providers/proxies` 或 `/proxies` 请求失败时，本次同步直接失败：`reachable=false`，`last_error` 记录脱敏后的网络/HTTP 错误，`last_success_at` 与节点/端口计数保持上次成功值；不写 runtime/状态文件，不修改数据库，现有代理行与账号绑定保留。

### 代理表同步与账号绑定

- 新节点插入为 `source='mihomo'` 的代理行，`label` 为节点名，`node_key`、`provider`、`node_type` 来自节点元数据；默认启用，测试状态为 `untested`。
- 同一 `node_key` 且 URL 未变：保留启用状态、测试结果、风险快照与账号绑定；`label`、`provider` 或 `node_type` 有变化时只更新这些元数据。
- 同一 `node_key` 但 URL 变化（例如端口重新分配）：更新 URL 与元数据，重置测试状态为 `untested` 并清空 `test_ip`、`test_location`、`test_latency_ms`，删除该代理的风险评分快照；仍绑定旧 URL 的账号会迁移到新 URL，运行时同步切换。
- `node_key` 变化但 URL 相同（接管已不在当前节点集合中的旧 mihomo 行）时会校验节点身份（`label`/`provider`/`node_type`）：
  - 身份相同：原地更新 `node_key` 与元数据，保留启用状态、测试结果、风险快照与账号绑定。
  - 身份不同：原地更新 `node_key` 与元数据，重置测试状态并清空测试字段、删除风险评分快照，但保留启用状态与账号绑定。
- URL 复用、互换或循环置换采用两阶段搬迁：所有需要改 URL 的活跃 mihomo 行先移到唯一临时 URL（`pending-mihomo://<行 ID>` 形式）释放 URL 唯一约束，再写入最终 URL；账号绑定按迁移前快照一次性从旧 URL 改写到新 URL，循环置换也能正确收敛。搬迁行同样重置测试状态、清理风险快照。
- URL 冲突保护：目标 URL 被手动代理占用时跳过该节点；被其他活跃 mihomo 行占用时，仅当对方会被退役或搬迁才可让出，否则跳过该节点。冲突消解会迭代到稳定。**手动代理行（`source='manual'`）永远不会被同步修改或删除。**
- 跳过统计口径：端口池耗尽发生在 runtime 生成之前，被跳过的节点没有端口、分组/listener，也不进入代理表；数据库 URL 冲突、重复等 backend 跳过发生在 runtime 生成之后，这些节点已占用端口并生成了分组/listener（仍计入 `node_count` 与 `ports_used`），但不会新增或修改代理表行，也不会删除占用方。`skipped` 为端口池耗尽与 backend 跳过之和。
- API 中消失的 mihomo 节点：在同一数据库事务中删除对应代理行、清理其风险评分快照，解绑仍引用其 URL 的账号，并从运行时代理池移除旧 URL。同一 `node_key` 的重复历史 mihomo 行也会被退役清理。
- 风险评分快照清理条件：URL 变化、URL 置换搬迁、接管时节点身份不同、或代理行退役删除；同一 `node_key` 且 URL 未变、或接管时身份相同的代理保留风险快照与测试结果。
- backend 成功后保存新的端口映射与节点身份状态；若状态文件保存失败会返回错误（runtime 与代理/绑定更新已应用，不保存新状态），下一轮同步重新收敛。节点/端口同步成功后，代理池运行时会被刷新；账号绑定、启用/禁用、测速、风险评分与自动均衡照常工作。

### backend 失败与收敛

- **提交前失败**（数据库事务未提交，返回 `同步代理数据失败: ...`）：runtime 重载成功后如果数据库/运行时 backend 更新失败，manager 会尽力把 runtime 文件恢复为本次同步前的内容并重新重载（旧 runtime 存在时重载 runtime 路径，首次生成时回滚为 `config.yaml` 基础配置），**不保存新的端口/身份状态**。
- 若恢复 runtime 或补偿重载本身也失败，会设置强制重载标记并在错误中附带 `恢复路由配置失败: ...`；下一轮同步会强制重载并重新同步数据库，最终收敛到一致状态。本次没有发生实际重载时无需补偿，直接返回 backend 错误。
- **提交后刷新失败**（数据库事务已提交、runtime 已更新，backend 返回 `mihomo 代理池运行时刷新失败: ...`）：manager 识别该错误后**不回滚 runtime**，继续保存新的端口/身份状态；本次返回错误并在 `last_error` 记录刷新失败，`reachable=true`，`node_count`/`ports_used`/`skipped`/`runtime_reloaded` 更新为本次结果，`last_success_at` 保持上次成功值。下一轮同步（默认 15 秒内或手动触发）会重新同步并刷新 store/代理池，成功后清除 `last_error` 并更新 `last_success_at`。若同时保存状态文件失败，则不更新本次计数，错误会同时附带 `保存 mihomo 状态失败` 与刷新失败原因，下一轮同步收敛。
- API 不可达、零节点保护、重载失败或提交前 backend 失败时保留上次成功计数与 `last_success_at`；仅提交后刷新失败会更新本次计数但保留 `last_success_at`。`last_error` 记录本次失败原因（secret 已脱敏），成功同步后清空。

### 手动代理兼容与页面行为

- 数据库迁移为 `proxies` 表新增 `source`、`node_key`、`provider`、`node_type` 列：既有行自动回填 `source='manual'`，手动历史行完整保留并继续生效。
- 代理页已移除手动「添加代理」入口和输入表单，改为展示 mihomo 节点源状态、同步按钮和节点来源/provider/类型徽标；搜索也覆盖来源、provider、节点类型与 node_key。
- mihomo 行在页面中**不可删除、不可编辑 URL 或标签**，也不参与批量选择；仍可启用/禁用、绑定账号、测速、风险评分与自动均衡。
- **服务端同样保护 mihomo 行**（管理 API）：
  - `DELETE /api/admin/proxies/:id` 对 mihomo 行返回 HTTP `409` `mihomo 节点由同步管理，不能删除`，不删除、不解绑。
  - `POST /api/admin/proxies/batch-delete` 过滤 mihomo 行，仅删除其中的手动行并在响应中返回 `skipped`（被过滤的 mihomo 行数）；若不存在可删除的手动行且至少过滤到一个 mihomo 行，则返回 HTTP `409` `mihomo 节点由同步管理，不能删除（已跳过 N 个）`。
  - `PATCH /api/admin/proxies/:id` 对 mihomo 行禁止修改 URL 或标签（请求体携带非 `null` 的 `url`/`label` 返回 HTTP `409` `mihomo 节点元数据由同步管理，不能修改`），仅允许修改 `enabled`。
  - `POST /api/admin/proxies/clean-error` 仅清理 `source='manual'` 的错误代理并解绑其账号；mihomo 错误行及其账号绑定保留。
- 管理 API `POST /api/admin/proxies` 仍保留，可新增手动代理（`source='manual'`），用于脚本或兼容旧流程。

---

## 与现有代理功能的关系

- **代理池来源变化，而非出站解析顺序变化**：mihomo 节点最终就是 `proxies` 表中的托管代理行（URL `http://mihomo:<port>`）。绑定账号、测速（`POST /api/admin/proxies/test`、`test-all`）、风险评分、自动均衡、故障隔离与 `ProxyPoolEnabled` 的 fail-closed 行为均沿用原有实现。
- **出口解析优先级不变**：

  ```text
  Resin（全局，Codex 渠道）
    > 账号 proxy_url > 分组代理 > 账号 ID 粘性代理池 > 全局 ProxyURL > 直连
  ```

  专用 mihomo 只是提供代理池条目，不会插队、不会覆盖 Resin，也不会改变全局代理、分组代理和账号绑定的优先级。详见 [proxy_pool.md](proxy_pool.md) 与 [CONFIGURATION.md](CONFIGURATION.md#代理配置)。
- **节点退役会影响绑定**：节点从订阅消失时，其代理行被删除、绑定该 URL 的账号被解绑；这些账号之后按现有代理池/全局代理规则调度（若开启代理池且无可用出口则 fail-closed，不会直连）。禁用某个 mihomo 节点则保留绑定并立即停止该出口，重新启用后恢复。

---

## 故障排查

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| 状态显示 `configured: false`，页面同步按钮禁用，`POST /api/admin/mihomo/sync` 返回 400 `未配置 mihomo` | 未设置 `CODEX_MIHOMO_API_URL`，或未使用 overlay / 重启未生效 | 确认启动命令包含 `-f docker-compose.mihomo.yml`，检查 codex2api 容器环境变量后重启 |
| `reachable: false`，`last_error` 为连接失败/超时 | mihomo 容器未启动、未就绪、服务名/端口不对，或 `external-controller` 绑定在容器回环 | `docker compose ... ps` 与 `logs mihomo`；确认配置为 `external-controller: 0.0.0.0:19091`，URL 为 `http://mihomo:19091`，两个服务处于同一 compose 项目网络 |
| `reachable: false`，`last_error` 包含 `HTTP 401` | `secret` 不匹配 | 统一共享 `config.yaml` 顶层 `secret` 与 `CODEX_MIHOMO_SECRET`（二者同时存在时以环境变量为准），重启或等待下一轮同步 |
| `reachable: true` 但 `last_error` 显示 `mihomo 重载路由配置失败` | runtime 配置无效、路径不对或 mihomo 拒绝重载 | 检查 `last_error`（secret 已脱敏），确认 `CODEX_MIHOMO_REMOTE_CONFIG_DIR` 为 mihomo 容器内实际配置目录（默认 `/root/.config/mihomo`），且基础 `config.yaml` 语法有效；失败时旧 runtime 已回滚、数据库未更新。若错误同时包含 `回滚路由配置失败`，下一轮同步会强制重载，修复后重试即可收敛 |
| `last_error` 包含 `同步代理数据失败` | 数据库提交前 backend 更新失败 | manager 已尝试恢复旧 runtime 并重新重载、未保存新状态；修复数据库/运行时问题后等待或触发下一次同步自动收敛。若同时包含 `恢复路由配置失败`，下一轮会强制重载 runtime |
| `last_error` 以 `mihomo 代理池运行时刷新失败` 开头 | 数据库已提交、runtime 已更新，但随后刷新 store/代理池失败（提交后错误） | 不回滚 runtime，新状态仍会保存；默认 15 秒内的下一轮同步或手动同步会重试刷新并清除错误。检查运行时刷新失败原因与日志；若同时包含 `保存 mihomo 状态失败`，检查共享目录权限/磁盘 |
| `last_error` 为 `mihomo 返回 0 个节点，已保留现有代理` | API 可达但订阅/节点提取为 0，且已有状态记录或 mihomo 代理行 | 这是零节点保护：已有代理与绑定被保留，未重载、未退役；检查 mihomo 订阅拉取与 provider 状态，恢复节点后下一轮同步自动更新。若确实要清空代理池，需先人工处理现有 mihomo 行（页面可禁用；物理删除需人工维护数据库，管理 API 删除返回 `409`，零节点同步不会清空现有行） |
| `last_error` 为 `检查现有 mihomo 代理失败` | 零节点检查时查询数据库失败 | 检查数据库连接与可用性，恢复后重试同步 |
| `last_error` 为 `无法读取共享 mihomo 配置` / `共享 mihomo 配置为空` | `./mihomo/config.yaml` 不存在、挂载路径不对或卷权限不足 | 确认宿主机 `./mihomo/config.yaml` 存在且非空，容器内 `/app/mihomo` 与 `/root/.config/mihomo` 挂载同一目录并可读写 |
| `last_error` 为 `生成路由配置失败` | 基础配置的 `proxy-groups` 或 `listeners` 使用了无法合并的行内结构 | 将这两节改为块列表（或删除/留空），重新同步 |
| `skipped` 大于 0，`ports_used` 等于 `port_count` | 节点数超过端口池容量，或同时存在 URL 冲突等 backend 跳过 | 调大 `CODEX_MIHOMO_PORT_COUNT`（并确认端口不冲突）或减少节点；因冲突跳过的节点需先处理占用行。端口池耗尽的节点不会出现在代理表与 runtime；backend 跳过的节点已占端口并进入 runtime，但不在代理表中 |
| 节点数正常但某节点未出现在代理页 | 节点被当作控制类型/控制名过滤、伪 provider（`Compatible`）被跳过、与 provider 节点同名的内联节点被去重、端口耗尽或 URL 冲突 | 查看 `skipped` 与 provider/proxies 原始 API 输出；若为 URL 冲突，该节点可能已占端口并进入 runtime（计入 `node_count`/`ports_used`）但因未写入代理表而不可见，需处理占用行；其余情况必要时改用内联或修正订阅；等待/触发同步 |
| 页面显示 `last_error` 且 `reachable: false`，但原有代理仍可用 | API 暂不可达，按设计保留上次成功数据 | 恢复 mihomo 容器或网络后等待下一次同步成功；无需清理数据库 |
| mihomo 重启后节点端口未恢复 | 重启后内存中的 runtime 分组/listener 丢失 | 下一轮同步会检查全部预期 `c2a-n-*` 分组，任一缺失即重新重载 runtime；也可点击「立即同步」 |
| 节点 URL/端口变化或 provider 重命名后测试状态被重置 | URL 变化、URL 置换或接管身份不同的节点会重置测试状态并删除风险快照 | 正常保护行为；绑定会迁移到新 URL，重新测速/评分即可。若 provider 重命名且同名节点唯一，端口会继承，仅身份变化时重置 |
| 删除或修改 mihomo 行返回 409 | 服务端保护由同步管理的 mihomo 行 | 删除被拒绝、URL/标签修改被拒绝属预期；仅可修改 `enabled`（启用/禁用），错误清理也只处理手动行 |
| 修改环境变量后无变化 | `CODEX_MIHOMO_*` 仅在进程启动时读取 | 重启 codex2api 容器 |

`last_error` 最多保留 300 个字符，写入前会移除显式或从 `config.yaml` 读取到的 secret（替换为 `****`）；管理接口与页面不会返回 secret 原文。

---

## 回滚方式

1. 停止 overlay 编排（compose 项目名仍沿用 `codex2api-sqlite`，命名卷与 SQLite 数据保留）：

   ```bash
   docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml down
   ```

   仅需停用 mihomo 服务而不重启 codex2api 时，可先执行 `docker compose -f docker-compose.sqlite.yml -f docker-compose.mihomo.yml stop mihomo`，但此时已同步代理行指向的 URL 会不可达。

2. 只使用基础 compose 重新启动，即移除 overlay 注入的 `CODEX_MIHOMO_API_URL`、`CODEX_MIHOMO_SHARED_DIR`、`CODEX_MIHOMO_PROXY_HOST` 与 mihomo 服务：

   ```bash
   docker compose -f docker-compose.sqlite.yml up -d
   ```

   若把这些变量写进了 `.env`，一并移除；未配置 `CODEX_MIHOMO_API_URL` 时后台同步不再运行。

3. 处理已同步的 mihomo 代理行：它们仍保留在代理表中，URL 指向已停止的 `http://mihomo:<port>`。原有手动代理行与绑定不受影响、可继续使用；请先在代理页通过启用/禁用开关禁用不再使用的 mihomo 行（或调用 `PATCH /api/admin/proxies/:id` 传 `{"enabled": false}`），再按需清理 `./mihomo` 目录。mihomo 行由服务端保护，`DELETE /api/admin/proxies/:id` 会返回 `409`，页面也不提供删除入口；确需物理清理时应人工维护数据库，勿依赖管理 API 删除或清理错误代理。停用后账号不会再使用这些出口，手动代理仍按原有代理池/全局代理规则工作；回滚后不再运行后台同步，已停用行保持原状。
