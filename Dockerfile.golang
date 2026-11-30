FROM golang:1.27 AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY server/src/contracts server/src/contracts
RUN CGO_ENABLED=0 go build -trimpath -o /out/mcp-for-shell ./cmd/mcp-for-shell

FROM node:26-slim AS web
WORKDIR /app
COPY package.json package-lock.json ./
COPY server/package.json server/
COPY web/package.json web/
RUN npm ci --no-audit --no-fund
COPY web web
RUN npm run build -w web

FROM debian:stable-slim
ENV DATA_DIR=/data HOST=0.0.0.0 PORT=8787
WORKDIR /app
COPY --from=web /app/web/dist web/dist
COPY --from=backend /out/mcp-for-shell /usr/local/bin/mcp-for-shell
RUN mkdir -p /data && chown 1000:1000 /data
USER 1000:1000
VOLUME ["/data"]
EXPOSE 8787
ENTRYPOINT ["/usr/local/bin/mcp-for-shell"]
