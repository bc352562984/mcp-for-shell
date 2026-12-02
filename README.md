# mcp-for-shell

一个通过网络（MCP Streamable HTTP）提供服务的 MCP Server。AI 客户端可以通过它用 SSH 在受管服务器上执行命令、读写文件，同一进程还提供 Web 管理面板。

## 功能

- **MCP 工具**：`list_environments`、`list_servers`、`get_server`、`exec_command`、`exec_batch`、`start_task` / `get_task_output` / `list_tasks` / `kill_task`、`list_dir`、`stat_path`、`ssh_read_file`、`ssh_write_file`、`ssh_edit_file`、`make_dir`、`remove_path`、`move_path`
- **服务器管理 MCP 工具**：有“增删改服务器”权限时可使用 `add_server`、`update_server`、`delete_server`、`test_server`；另行启用“确认首次 SSH 主机指纹”权限后可调用 `trust_server_fingerprint`。
- **sudo 交互**：命令里的 `sudo` 会被自动接管。优先使用面板中保存的 sudo 密码；没有保存或密码错误时，在面板中实时输入（客户端支持 URL elicitation 时会直接弹出链接）。密码不经过 AI。兼容 sudo 和 sudo-rs。
- **文件读写**：基于 SFTP；覆盖写入使用临时文件加 rename，保留原权限，可选 `.bak` 备份；`use_sudo` 可读写 root 文件。
- **后台任务和批量执行**：长命令放到后台，增量读取输出；按名称或标签批量执行，可设并发数和失败即停。
- **面板**：环境目录（说明、服务器数量、排序），环境内服务器管理（加密存储凭据、测试连接、主机指纹确认）、API 令牌（按服务器限定访问范围）、执行记录（只存命令和输出摘要，可导出 CSV、单条删除或勾选批量删除）、统计图表、后台任务实时输出、sudo 待输入、命令黑名单和禁止路径。

## 安全模型

- MCP 端点需要 `Authorization: Bearer <令牌>`；面板使用单管理员账号，session cookie 为 HttpOnly + SameSite=Strict。
- 登录密码、私钥和 sudo 密码用 AES-256-GCM 加密，主密钥来自 `MASTER_KEY` 或 `DATA_DIR/master.key`。
- 首次连接必须经用户核对并确认主机指纹（管理面板，或单独授权的 MCP `trust_server_fingerprint` 工具），之后指纹变化会拒绝连接。
- 命令黑名单只用来挡住明显的误操作，不能替代最小权限账号。生产环境建议为 AI 使用专门的低权限用户。
- 默认使用 HTTP，适用于受信任的内网或 VPN。启用 HTTPS 可设置 `TLS_ENABLED=true` 和 `TLS_CERT` / `TLS_KEY`，也可交给反向代理终止 TLS，并设置 `TRUST_PROXY=true` 和 `PUBLIC_URL=https://...`。

## 环境与服务器分层管理

面板先进入“环境管理”，只展示环境说明、服务器总数、已启用数和待确认指纹数。进入某个环境后才查询其中一页服务器，默认每页 20 台，最多 100 台。可搜索名称、SSH 地址、用户名、标签或说明，再叠加标签、状态和访问方式筛选；筛选、计数和分页均由数据库完成。

初始提供“生产环境”和“测试环境”，升级前没有分配环境的服务器位于“未分组”。环境支持新建、改名、编辑说明、删除和调整顺序；删除环境会把其中的服务器移到“未分组”，不会删除服务器。服务器表单可选择其他环境完成迁移。“未分组”使用虚拟 ID `0`，不能改名或删除。原 `/servers` 地址会跳转到环境目录。

### Agent 的发现流程

1. `list_environments`：查看环境名称、用途和当前令牌可访问且已启用的服务器数量，不返回机器明细。支持 `query`、`page`、`page_size`。
2. `list_servers`：必须用 `environment_id` 或 `environment` 指定一个环境，再按关键词或标签查询。返回简短的 `name`、`description`、`tags`、`readonly`；长说明或过多标签截断时返回 `details_truncated: true`。
3. `get_server`：按全局唯一的服务器 `name` 获取完整公开配置，包括 SSH 地址、环境、标签、说明、默认目录、只读与 sudo 设置。不会读取或解密凭据。

已知准确服务器名称时，可以直接调用 `get_server` 或单机操作工具。Agent 应根据目标选择环境和搜索条件，按需翻页，避免自动扫描所有环境和所有分页。

例如先调用 `list_environments`，参数 `{"page":1,"page_size":20}`，得到类似：

```json
{
  "items": [
    {"id":1,"name":"生产环境","description":"线上 API 和任务服务","server_count":1200},
    {"id":2,"name":"测试环境","description":"联调和回归验证","server_count":35}
  ],
  "total":2,
  "page":1,
  "page_size":20,
  "has_more":false,
  "next_page":null
}
```

再调用 `list_servers`，参数 `{"environment_id":1,"query":"worker","tag":"docker","page":1,"page_size":20}`。返回同样的分页结构，额外包含 `environment_id`；`total` 是所有条件和服务器权限取交集后的数量。两个目录工具默认每页 20 条，上限 100 条。环境 ID 为 `0` 或名称为 `"未分组"` 时查询未分组服务器；同时提供 ID 和名称时，两者必须指向同一环境。查询不会隐式创建环境。

受限令牌只看到含有可访问且已启用服务器的环境，其计数不包含未授权或停用服务器。允许全部服务器的令牌也能看到空环境，便于选择已有环境。三个目录工具始终可用，但始终遵守服务器范围；它们不授予命令执行或服务器管理权限。

### 添加或编辑服务器时自动创建环境

有“增删改服务器”权限的 MCP 令牌可直接指定目标环境名称。例如 `add_server`：

```json
{
  "name": "test-worker-01",
  "host": "192.0.2.10",
  "username": "ops",
  "auth_type": "key",
  "environment": "验收环境",
  "tags": ["docker", "arm64"]
}
```

如果“验收环境”不存在，服务端会自动创建并将该服务器放入其中，结果包含 `environment_created: true`；已有环境则复用并返回 `false`。环境和服务器在同一数据库事务中保存，重复服务器名、无效字段或保存失败不会留下新环境。

`update_server` 也支持同样的行为，例如 `{"name":"test-worker-01","environment":"预发布环境"}`，无需新增环境编辑 MCP 工具。环境改名、说明和删除仍在管理面板操作。

| `environment` 参数 | 添加服务器 | 编辑服务器 |
| --- | --- | --- |
| 省略 | 放入未分组 | 保留原环境 |
| 已有环境名称 | 放入该环境 | 迁移到该环境 |
| 不存在的合法名称 | 创建环境并加入 | 创建环境并迁移 |
| `null` 或 `"未分组"` | 放入未分组 | 移入未分组 |
| 空白、超过长度上限或含内部换行 | 拒绝 | 拒绝且不修改其他字段 |

名称会去掉首尾空白，沿用数据库的名称匹配规则；不会模糊匹配或自动纠正拼写。仅修改所属环境不改变 SSH 连接版本，也不会中断已有连接或后台任务。服务器名称继续全局唯一，不因迁移而改变授权范围。新环境默认说明为空，可在面板补充用途。

### API 令牌与执行记录筛选

创建或编辑令牌时，通过远程搜索选择环境，再分页选择服务器；翻页、切换环境和清除搜索都保留已选项。“本页”只选当前页，“选择环境全部匹配服务器”是明确的批量选择操作，只获取名称快照。授权仍按服务器名称保存，之后新加入该环境的机器不会自动获得授权。已删除服务器的历史授权名称会保留，编辑时可以明确移除。

`serverScope: null` 表示全部服务器；`serverScope: []` 表示没有服务器权限，不能把空选择转换成全部权限。令牌列表只载入授权数量，打开预览或编辑时才读取相应名单。执行记录中的服务器筛选也先选择环境，再远程搜索服务器。

### 接口变化与批量执行

本次目录接口属于不兼容变更，更新服务后请刷新 MCP 工具列表或重新连接，并更新自定义客户端：

- `list_servers {}` 不再返回全部服务器；必须指定环境。返回值从数组改为包含 `items` 和分页信息的对象。
- 新增 `list_environments`、`get_server`，已有服务器权限标识和静态授权名单保留。
- `exec_batch` 仅按 `tag` 选择目标时必须指定环境，避免相同标签跨环境执行。显式 `servers` 名称列表可单独使用；名称、标签、环境同时提供时取交集，显式名称属于其他环境会拒绝整个调用。每批最多 100 台，超过上限会拒绝，不会静默只执行前 100 台。
- 同步批量响应按每台预算控制总输出长度，截断时明确标记；需要增量日志的作业请使用 `background: true` 和 `get_task_output`。

管理面板接口同样使用服务端分页，参数名采用 camelCase：

| 管理员接口 | 用途 |
| --- | --- |
| `GET /api/environments?page=1&pageSize=20&query=生产&includeUngrouped=true` | 环境摘要与计数，返回 `{rows,total,page,pageSize}` |
| `GET /api/environments/{id}` | 单个环境摘要，支持虚拟 ID `0` |
| `GET /api/servers?environmentId=1&page=1&pageSize=20&query=worker` | 环境内分页服务器公开配置，可叠加 `tag`、`status`、`access` |
| `GET /api/servers/{id}` | 单机公开配置，供编辑表单使用 |
| `GET /api/servers?allEnvironments=true&query=worker` | 明确要求跨环境搜索，仍然分页；不支持省略范围直接拉取全量 |

以上接口都需要面板管理员登录，不能用 MCP Bearer 令牌代替管理员会话。

## 通过 MCP 验证 SSH 主机指纹

1. 使用 `add_server` 注册服务器，不会自动信任主机。
2. 调用 `test_server`，参数如 `{"name":"worker-01"}`。未信任时仅探测主机指纹（`status: "untrusted"`），不发送 SSH 登录凭据。
3. 通过可信独立来源（例如服务器控制台的 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`，按协商的主机密钥类型选择对应公钥）核对完整 SHA256 指纹，并由用户明确确认。
4. 可在管理面板信任，或给专用令牌单独勾选“确认首次 SSH 主机指纹”权限，调用 `trust_server_fingerprint`，传入服务器名称 `name` 和核对过的完整 `fingerprint`。服务端重新探测、一致后才首次保存；已有可信指纹不允许用 MCP 覆盖，指纹变化须停止连接并在管理面板核实处理。
5. 再次调用 `test_server`；只有返回 `ok: true`、`matches: true`、`status: "verified"` 才表示 SSH 登录成功。

`test_server` 属于现有的 `manage_servers` 权限；`trust_server_fingerprint` 是独立显式授权项，不会自动授予已有令牌。两者都遵守令牌服务器范围，并记录审计；不执行远程命令，不返回登录凭据。升级后重新连接 MCP 以获取工具列表。

## 删除执行记录

登录管理面板后，在“执行记录”每行的操作栏点击“删除”，或勾选当前页的记录后点击“删除选中”。确认后会永久删除对应的命令和输出摘要，统计图表和后续 CSV 导出会根据剩余记录计算；需要保留时可先导出 CSV。切换筛选条件或翻页会清除勾选。

正在执行或等待 sudo 的记录暂时不能删除，执行结束后才可操作。批量请求若包含进行中的记录，整批拒绝，不会只删除其中一部分。删除记录不等于撤销已执行的远程操作。

管理员接口为 `DELETE /api/audit/{id}` 和 `POST /api/audit/delete`（JSON 请求体 `{"ids":[1,2,3]}`，每次最多 1000 个 ID），均需要面板登录会话，成功返回实际删除条数 `{"deleted":3}`。批量请求忽略已不存在的 ID，重复 ID 只计一次。

## 运行

后端使用 Go 1.26 或更高版本构建。HTTP、MCP、SSH/SFTP、任务、sudo 交互和 SQLite 在同一个 Go 进程内运行。

```sh
cp .env.example .env
go run ./cmd/mcp-for-shell
```

在构建机上运行 `npm ci && npm run build` 可生成管理面板 `web/dist`。部署 Linux ARM64 时，把该目录和下列命令生成的程序放在同一服务目录下，使用 `./mcp-for-shell -root .` 启动。目标机只需可执行程序、静态面板和配置。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o mcp-for-shell ./cmd/mcp-for-shell
```

默认端口为 8787，面板地址为 `/`，MCP 端点为 `/mcp`。`-root` 指定配置和数据根目录，`-env-file=` 可关闭环境文件加载。SQLite WAL 数据请使用本地文件系统。容器部署可运行 `docker compose up -d --build`。

同一主机用多个端口并行运行时，给每个实例分别设置 `DATA_DIR` 和 `SESSION_COOKIE_NAME`，使面板登录会话与各自的数据目录对应。

批量作业与单机执行使用相同的提权规则：root 账户直接执行，开启默认 sudo 的主机自动提权，只读主机禁止 sudo。并发数由 `EXEC_BATCH_DEFAULT_CONCURRENCY`（默认 5）和 `EXEC_BATCH_MAX_CONCURRENCY`（默认 20）控制，调用时传入的 `concurrency` 超过上限会按上限执行。提权先通过独立的 sudo 验证步骤，再执行命令或启动 SFTP 子系统。首次探测返回待核对的 SSH 主机指纹，信任后再次测试即可验证登录凭据。

从旧版迁移前，等待作业结束，停止旧进程并备份整个 `DATA_DIR` 和原有 `MASTER_KEY`。后端自动将数据库升级到 schema v5，增加环境说明和目录查询索引，保留服务器、环境 ID、归属、密文、令牌及排序。部署回退时，停止新进程，恢复升级前的完整数据备份，并使用对应旧程序、配置和密钥；备份之后新增或修改的数据不在回退快照中。切换后重新登录面板并建立 MCP 会话。

`go test ./...` 运行 Go 测试。运行 `sh test/go-smoke.sh` 可在独立 Docker 容器中验证真实 OpenSSH 操作。验证旧版数据库、进程锁、Node / Go 凭据兼容以及升级前备份恢复时，在开发机准备固定版本的旧后端（需要 Node 24+）：

```sh
git worktree add --detach ../mcp-for-shell-legacy 48111f28fc9ccef3aed66adfff38be4c65e29c1e
export MCP_LEGACY_ROOT="$(cd ../mcp-for-shell-legacy && pwd)"
(cd "$MCP_LEGACY_ROOT" && npm ci)
npm ci
go test -count=1 ./...
npm run test:go-compat
```

## 接入 MCP 客户端

文件读写工具使用 `ssh_` 前缀，避免与客户端内置的同名文件工具冲突：`read_file` → `ssh_read_file`、`write_file` → `ssh_write_file`、`edit_file` → `ssh_edit_file`。参数和文件操作行为不变。升级并重启服务后，在客户端刷新工具列表或重新连接 MCP，并更新手写调用和提示词中的旧名称；旧名称不再注册。API 令牌的权限标识仍使用原来的 `read_file`、`write_file`、`edit_file`，已有授权无需修改。

先在面板的“API 令牌”页面创建令牌。接入时需要两项信息：

- 地址：`http://<host>:8787/mcp`，传输方式为 Streamable HTTP
- 请求头：`Authorization: Bearer <令牌>`

令牌等同于服务器的 shell 权限。不要把写着明文令牌的配置文件提交到 git，优先用环境变量引用。

### Claude Code

命令行添加：

```bash
claude mcp add --transport http mcp-shell http://<host>:8787/mcp --header "Authorization: Bearer <令牌>"
```

也可以写配置文件。项目级配置放在项目根目录的 `.mcp.json`，用户级配置放在 `~/.claude.json` 的 `mcpServers` 字段：

```json
{
  "mcpServers": {
    "mcp-shell": {
      "type": "http",
      "url": "http://<host>:8787/mcp",
      "headers": {
        "Authorization": "Bearer ${MCP_SHELL_TOKEN}"
      }
    }
  }
}
```

`${MCP_SHELL_TOKEN}` 会从环境变量中读取，启动 Claude Code 前先设置这个变量。

### Cursor

`~/.cursor/mcp.json`（全局）或项目下的 `.cursor/mcp.json`：

```json
{
  "mcpServers": {
    "mcp-shell": {
      "url": "http://<host>:8787/mcp",
      "headers": {
        "Authorization": "Bearer <令牌>"
      }
    }
  }
}
```

### VS Code（Copilot Chat）

项目下的 `.vscode/mcp.json`。首次使用时 VS Code 会提示输入令牌并加密保存：

```json
{
  "inputs": [
    { "type": "promptString", "id": "mcp-shell-token", "description": "mcp-for-shell API 令牌", "password": true }
  ],
  "servers": {
    "mcp-shell": {
      "type": "http",
      "url": "http://<host>:8787/mcp",
      "headers": {
        "Authorization": "Bearer ${input:mcp-shell-token}"
      }
    }
  }
}
```

### 只支持 stdio 的客户端（如 Claude Desktop 的配置文件）

用 [`mcp-remote`](https://www.npmjs.com/package/mcp-remote) 把远程 HTTP 端点桥接成本地 stdio。以 Claude Desktop 的 `claude_desktop_config.json` 为例：

```json
{
  "mcpServers": {
    "mcp-shell": {
      "command": "npx",
      "args": [
        "-y",
        "mcp-remote",
        "http://<host>:8787/mcp",
        "--allow-http",
        "--header",
        "Authorization:${MCP_SHELL_AUTH}"
      ],
      "env": {
        "MCP_SHELL_AUTH": "Bearer <令牌>"
      }
    }
  }
}
```

- `--allow-http` 用于远程明文 HTTP 地址。启用 HTTPS 后可以去掉。
- 令牌放在 `env` 里通过 `${MCP_SHELL_AUTH}` 引用，是为了避开部分客户端在 Windows 上对参数中空格的处理问题。

### 其他客户端

支持 Streamable HTTP 的客户端，填写上面的地址和请求头即可。各客户端的字段名不同（`url` / `serverUrl`、`headers` / `requestInit.headers`），以客户端自己的文档为准。

## 开发

```bash
npm run dev               # 启动 Go 后端
npm run dev:web           # 面板（Vite，端口 5173，/api 和 /mcp 代理到 8787）
npm run typecheck
```

端到端冒烟测试（需要一台可用的 sshd 和正在运行的服务）：

```bash
ADMIN_PASSWORD=... SSH_HOST=127.0.0.1 SSH_PORT=2222 SSH_USER=devops SSH_PASS=... npm run smoke
```

### 每台服务器的默认 sudo

在“服务器管理”中勾选“默认使用 sudo 执行命令”，该主机的 `exec_command`、`start_task` 和 `exec_batch` 就会自动用 sudo 调用外部命令。新建或升级后的主机默认关闭此选项。`get_server` 的 `default_sudo` 字段显示当前设置。

远端 sudoers 仍逐条核对实际程序及参数。例如 `id -u && whoami` 会分别以 sudo 调用两个程序，显式写出的 sudo 会保留。工作目录、变量展开和重定向由登录账号的 shell 处理。若需以提权身份写文件，可使用文件工具的 `use_sudo`。只读模式会关闭默认 sudo。批量作业中每台需要密码的主机会各自发起一次 sudo 密码请求。

## 已知限制

- 后台任务保存在内存中，服务重启会中断运行中的任务（审计记录会标为“中断”）。
- 远端命令由 `/bin/sh` 解释。
- 面板为命令行中显式写出或自动添加的 sudo 处理认证。外部脚本内部发起的 sudo 由远端处理。若目标机要求 sudo 密码并使用默认的终端时间戳，安装 util-linux 的 `/usr/bin/script` 可让管道、子 shell 和 `exec` 共用本次认证，显式写出的 sudo 和默认 sudo 均适用。缺少该程序时，只有由命令行直接执行的 sudo 能沿用认证，管道等位置的 sudo 会报 `interactive authentication is required`。
- 终止超时或被 kill 的命令时，会向远端进程组发送 TERM 和 KILL；经 sudo 以 root 身份运行的子进程可能无法被普通用户杀掉。
