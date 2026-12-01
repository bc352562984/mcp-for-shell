# mcp-for-shell

一个通过网络（MCP Streamable HTTP）提供服务的 MCP Server。AI 客户端可以通过它用 SSH 在受管服务器上执行命令、读写文件，同一进程还提供 Web 管理面板。

## 功能

- **MCP 工具**：`list_servers`、`exec_command`、`exec_batch`、`start_task` / `get_task_output` / `list_tasks` / `kill_task`、`list_dir`、`stat_path`、`ssh_read_file`、`ssh_write_file`、`ssh_edit_file`、`make_dir`、`remove_path`、`move_path`
- **服务器管理 MCP 工具**：有“增删改服务器”权限时可使用 `add_server`、`update_server`、`delete_server`、`test_server`；另行启用“确认首次 SSH 主机指纹”权限后可调用 `trust_server_fingerprint`。
- **sudo 交互**：命令里的 `sudo` 会被自动接管。优先使用面板中保存的 sudo 密码；没有保存或密码错误时，在面板中实时输入（客户端支持 URL elicitation 时会直接弹出链接）。密码不经过 AI。兼容 sudo 和 sudo-rs。
- **文件读写**：基于 SFTP；覆盖写入使用临时文件加 rename，保留原权限，可选 `.bak` 备份；`use_sudo` 可读写 root 文件。
- **后台任务和批量执行**：长命令放到后台，增量读取输出；按名称或标签批量执行，可设并发数和失败即停。
- **面板**：服务器管理（加密存储凭据、测试连接、主机指纹确认）、API 令牌（按服务器限定访问范围）、执行记录（只存命令和输出摘要，可导出 CSV、单条删除或勾选批量删除）、统计图表、后台任务实时输出、sudo 待输入、命令黑名单和禁止路径。

## 安全模型

- MCP 端点需要 `Authorization: Bearer <令牌>`；面板使用单管理员账号，session cookie 为 HttpOnly + SameSite=Strict。
- 登录密码、私钥和 sudo 密码用 AES-256-GCM 加密，主密钥来自 `MASTER_KEY` 或 `DATA_DIR/master.key`。
- 首次连接必须经用户核对并确认主机指纹（管理面板，或单独授权的 MCP `trust_server_fingerprint` 工具），之后指纹变化会拒绝连接。
- 命令黑名单只用来挡住明显的误操作，不能替代最小权限账号。生产环境建议为 AI 使用专门的低权限用户。
- 默认使用 HTTP，适用于受信任的内网或 VPN。启用 HTTPS 可设置 `TLS_ENABLED=true` 和 `TLS_CERT` / `TLS_KEY`，也可交给反向代理终止 TLS，并设置 `TRUST_PROXY=true` 和 `PUBLIC_URL=https://...`。

## 服务器环境与筛选

在服务器页点击“管理环境”可新建、重命名和删除环境。初始提供“生产环境”和“测试环境”，原有服务器位于“未分组”。在服务器表单的“所属环境”中分配或移动机器，删除环境后组内机器回到“未分组”。

拖动环境标题左侧的手柄可调整顺序，也可以将焦点移到手柄后按上下方向键。“未分组”同样可以移动。顺序保存在服务端，打开列表时只展开第一个环境。每个环境独立分页，默认每页 20 台，可切换为 10、50 或 100 台。可搜索名称、SSH 地址、用户名、标签或说明，再叠加环境、标签、状态和访问方式筛选。MCP 的 `list_servers` 也支持按 `environment` 和 `tag` 取交集，结果遵循令牌的服务器授权范围。

有“增删改服务器”权限的 MCP 令牌可在 `add_server` 中通过 `environment` 指定已有环境，例如：

```json
{
  "name": "worker-01",
  "host": "192.0.2.10",
  "username": "ops",
  "auth_type": "key",
  "environment": "生产环境",
  "tags": ["docker", "arm64"]
}
```

`update_server` 同样支持 `environment`，例如 `{"name":"worker-01","environment":"测试环境"}`。新增时省略环境会放入“未分组”，修改时省略则保留原环境；传 `null` 或 `"未分组"` 可移出环境。环境名称会去掉首尾空白，按数据库名称规则匹配；空白或不存在的名称会报错，不会自动创建环境或留下部分修改。仅调整所属环境不会中断现有 SSH 连接或后台任务。更新服务后，需在 MCP 客户端刷新工具列表或重新连接以获取新参数。

创建或编辑 API 令牌时，选择“按环境选择”，点击环境名称即可分页浏览其中的服务器。勾选环境会选中该环境所有页的服务器，“本页”只选当前页。搜索时，环境复选框作用于该环境所有匹配项。翻页、切换环境或清除搜索都保留已选项。授权按服务器名称保存，之后加入该环境的机器需单独勾选。令牌列表中可点击已授权台数分页查看名单。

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

从旧版迁移前，等待作业结束，停止旧进程并备份整个 `DATA_DIR` 和原有 `MASTER_KEY`。Go 后端沿用已有的数据库、密钥和令牌。若需回滚，停止 Go 进程后，用原部署版本、原配置和数据目录启动旧服务。切换后重新登录面板并建立 MCP 会话。

`go test ./...` 运行 Go 测试。运行 `sh test/go-smoke.sh` 可在独立 Docker 容器中验证真实 OpenSSH 操作。验证旧版数据库、进程锁以及 Node → Go → Node 回滚时，在开发机准备固定版本的旧后端（需要 Node 24+）：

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

在“服务器管理”中勾选“默认使用 sudo 执行命令”，该主机的 `exec_command`、`start_task` 和 `exec_batch` 就会自动用 sudo 调用外部命令。新建或升级后的主机默认关闭此选项。`list_servers` 的 `default_sudo` 字段显示当前设置。

远端 sudoers 仍逐条核对实际程序及参数。例如 `id -u && whoami` 会分别以 sudo 调用两个程序，显式写出的 sudo 会保留。工作目录、变量展开和重定向由登录账号的 shell 处理。若需以提权身份写文件，可使用文件工具的 `use_sudo`。只读模式会关闭默认 sudo。批量作业中每台需要密码的主机会各自发起一次 sudo 密码请求。

## 已知限制

- 后台任务保存在内存中，服务重启会中断运行中的任务（审计记录会标为“中断”）。
- 远端命令由 `/bin/sh` 解释。
- 面板为命令行中显式写出或自动添加的 sudo 处理认证。外部脚本内部发起的 sudo 由远端处理。若目标机要求 sudo 密码并使用默认的终端时间戳，安装 util-linux 的 `/usr/bin/script` 可让管道、子 shell 和 `exec` 共用本次认证，显式写出的 sudo 和默认 sudo 均适用。缺少该程序时，只有由命令行直接执行的 sudo 能沿用认证，管道等位置的 sudo 会报 `interactive authentication is required`。
- 终止超时或被 kill 的命令时，会向远端进程组发送 TERM 和 KILL；经 sudo 以 root 身份运行的子进程可能无法被普通用户杀掉。
