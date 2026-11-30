#!/bin/sh
# Run the Go image and a disposable OpenSSH fixture in one network-isolated container.
set -eu
cd "$(dirname "$0")/../.."
suffix=$(date +%s)-$$
app=mcp-shell-smoke-app:$suffix
fixture=mcp-shell-smoke-sshd:$suffix
container=mcp-shell-smoke-$suffix
cleanup() {
  docker rm -f "$container" >/dev/null 2>&1 || true
  docker image rm "$fixture" "$app" >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM
docker build -f Dockerfile.golang -t "$app" .
docker build --build-arg "APP_IMAGE=$app" -t "$fixture" -f - . <<'DOCKERFILE'
ARG APP_IMAGE=mcp-for-shell:go
FROM ${APP_IMAGE} AS app
FROM node:26-slim
WORKDIR /app
COPY --from=app /usr/local/bin/mcp-for-shell /usr/local/bin/mcp-for-shell
COPY --from=app /app/web/dist /app/web/dist
COPY package.json package-lock.json ./
COPY server/package.json server/
COPY web/package.json web/
RUN npm ci --omit=dev --no-audit --no-fund -w server
RUN apt-get update && apt-get install -y --no-install-recommends openssh-server sudo procps \
    && rm -rf /var/lib/apt/lists/* \
    && rm -f /etc/ssh/ssh_host_*_key* \
    && useradd --create-home --shell /bin/bash --groups sudo fixture
COPY server/test/smoke.ts /app/server/test/smoke.ts
DOCKERFILE
docker run --rm --init --name "$container" --network none --tmpfs /data:uid=1000,gid=1000,mode=0700 \
  --entrypoint /bin/sh -i "$fixture" -eu <<'TEST'
export DATA_DIR=/data HOST=127.0.0.1 PORT=8787 BASE=http://127.0.0.1:8787 PUBLIC_URL=http://127.0.0.1:8787
export SSH_HOST=127.0.0.1 SSH_PORT=2222 SSH_USER=fixture
SSH_PASS=$(node -p "require('crypto').randomBytes(24).toString('base64url')")
ADMIN_PASSWORD=$(node -p "require('crypto').randomBytes(24).toString('base64url')")
export SSH_PASS ADMIN_PASSWORD
printf '%s:%s\n' "$SSH_USER" "$SSH_PASS" | chpasswd
mkdir -p /run/sshd
ssh-keygen -A >/dev/null
/usr/sbin/sshd -p "$SSH_PORT" -o "ListenAddress=$SSH_HOST" -o PermitRootLogin=no -o PasswordAuthentication=yes
runuser -u node -- env PATH=/nonexistent /usr/local/bin/mcp-for-shell > /tmp/mcp-smoke.log 2>&1 &
app_pid=$!
trap 'kill "$app_pid" 2>/dev/null || true' EXIT
if ! node --input-type=module <<'READY'
import { setTimeout as delay } from 'node:timers/promises';
const deadline = Date.now() + 20000;
for (;;) {
  const response = await fetch(process.env.BASE + '/healthz').catch(() => null);
  if (response?.ok) break;
  if (Date.now() >= deadline) throw new Error('Go backend did not become ready');
  await delay(100);
}
const page = await fetch(process.env.BASE + '/servers');
if (!page.ok || !(await page.text()).includes('id="app"')) throw new Error('built Vue panel is unavailable');
READY
then
  cat /tmp/mcp-smoke.log >&2
  exit 1
fi
node server/test/smoke.ts
TEST
