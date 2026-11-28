# mcp-for-shell

一个通过网络（MCP Streamable HTTP）提供服务的 MCP Server。AI 客户端可以通过它用 SSH 在受管服务器上执行命令、读写文件，同一进程还提供 Web 管理面板。

## 功能

- **MCP 工具**：`list_servers`、`exec_command`、`exec_batch`、`start_task` / `get_task_output` / `list_tasks` / `kill_task`、`list_dir`、`stat_path`、`read_file`、`write_file`、`edit_file`、`make_dir`、`remove_path`、`move_path`
- **sudo 交互**：命令里的 `sudo` 会被自动接管。优先使用面板中保存的 sudo 密码；没有保存或密码错误时，在面板中实时输入（客户端支持 URL elicitation 时会直接弹出链接）。密码不经过 AI。兼容 sudo 和 sudo-rs。
- **文件读写**：基于 SFTP；覆盖写入使用临时文件加 rename，保留原权限，可选 `.bak` 备份；`use_sudo` 可读写 root 文件。
- **后台任务和批量执行**：长命令放到后台，增量读取输出；按名称或标签批量执行，可设并发数和失败即停。
- **面板**：服务器管理（加密存储凭据、测试连接、主机指纹确认）、API 令牌（按服务器限定访问范围）、执行记录（只存命令和输出摘要，可导出 CSV）、统计图表、后台任务实时输出、sudo 待输入、命令黑名单和禁止路径。

## 安全模型

- MCP 端点需要 `Authorization: Bearer <令牌>`；面板使用单管理员账号，session cookie 为 HttpOnly + SameSite=Strict。
- 登录密码、私钥和 sudo 密码用 AES-256-GCM 加密，主密钥来自 `MASTER_KEY` 或 `DATA_DIR/master.key`。
- 首次连接必须在面板中确认主机指纹，之后指纹变化会拒绝连接。
- 命令黑名单只用来挡住明显的误操作，不能替代最小权限账号。生产环境建议为 AI 使用专门的低权限用户。
- **v1 只支持 HTTP**：令牌和密码以明文在网络上传输，只应在内网或 VPN 中使用。需要 HTTPS 时可设置 `TLS_ENABLED=true` 和 `TLS_CERT` / `TLS_KEY`，或者放在反向代理后面并设置 `TRUST_PROXY=true` 和 `PUBLIC_URL=https://...`。

## 运行

需要 Node.js 24 或更高版本（服务端直接运行 TypeScript，不需要构建）。

```bash
cp .env.example .env      # 至少设置 ADMIN_PASSWORD 和 PUBLIC_URL
npm install
npm run build             # 构建面板
npm start                 # http://<host>:8787/ 为面板，/mcp 为 MCP 端点
```

`DATA_DIR` 必须放在 Linux 本地文件系统上。SQLite 的 WAL 模式在 WSL 的 `/mnt/<盘符>` 和 NFS 上会卡死。

Docker：

```bash
docker compose up -d --build
```

## 接入 MCP 客户端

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

- `--allow-http`：v1 只提供 HTTP，`mcp-remote` 默认只允许 HTTPS 或 localhost，所以需要这个参数。启用 HTTPS 后可以去掉。
- 令牌放在 `env` 里通过 `${MCP_SHELL_AUTH}` 引用，是为了避开部分客户端在 Windows 上对参数中空格的处理问题。

### 其他客户端

支持 Streamable HTTP 的客户端，填写上面的地址和请求头即可。各客户端的字段名不同（`url` / `serverUrl`、`headers` / `requestInit.headers`），以客户端自己的文档为准。

## 开发

```bash
npm run dev               # 服务端，文件变更后自动重启
npm run dev:web           # 面板（Vite，端口 5173，/api 和 /mcp 代理到 8787）
npm run typecheck
```

端到端冒烟测试（需要一台可用的 sshd 和正在运行的服务）：

```bash
cd server
ADMIN_PASSWORD=... SSH_HOST=127.0.0.1 SSH_PORT=2222 SSH_USER=devops SSH_PASS=... npm run smoke
```

## 已知限制

- 后台任务保存在内存中，服务重启会中断运行中的任务（审计记录会标为“中断”）。
- 命令由远端用户的登录 shell 执行，需要 POSIX 兼容的 shell（bash、sh、zsh）；fish 等 shell 下 sudo 接管不生效。
- sudo 接管只对命令中直接出现的 `sudo` 生效，对脚本内部调用的 sudo 不生效。
- 终止超时或被 kill 的命令时，会向远端进程组发送 TERM 和 KILL；经 sudo 以 root 身份运行的子进程可能无法被普通用户杀掉。
