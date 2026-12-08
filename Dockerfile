FROM --platform=$BUILDPLATFORM golang:1.24-bookworm AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/quota-opener ./cmd/quota-opener

FROM node:22-bookworm-slim AS cli-builder
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

ARG CODEX_VERSION=latest
RUN mkdir -p /out
RUN npm install -g "@openai/codex@${CODEX_VERSION}" \
    && while IFS= read -r -d '' candidate; do \
        if [[ "$(od -An -tx1 -N4 "$candidate" | tr -d '[:space:]')" == 7f454c46 ]]; then \
            install -m 0755 "$candidate" /out/codex; \
            break; \
        fi; \
    done < <(find -L "$(npm root -g)/@openai" -type f -name codex -print0) \
    && if [[ ! -x /out/codex ]]; then echo 'Codex ELF binary not found' >&2; exit 1; fi

RUN curl -fsSL https://antigravity.google/cli/install.sh | bash \
    && agy="$(readlink -f "$HOME/.local/bin/agy")" \
    && test "$(od -An -tx1 -N4 "$agy" | tr -d '[:space:]')" = 7f454c46 \
    && install -m 0755 "$agy" /out/agy

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tini tzdata \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go-builder /out/quota-opener /usr/local/bin/quota-opener
COPY --from=cli-builder /out/codex /usr/local/bin/codex
COPY --from=cli-builder /out/agy /usr/local/bin/agy
COPY config.example.json /app/config.example.json
RUN mkdir -p /config && codex --version && agy --help >/dev/null && quota-opener --help >/dev/null

ENV TZ="Asia/Shanghai" CONFIG_PATH="/config/config.json" CODEX_HOME="/root/.codex"
VOLUME ["/config", "/root/.codex", "/root/.gemini"]
WORKDIR /app
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["quota-opener"]
