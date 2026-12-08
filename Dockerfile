FROM node:22-bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends bash ca-certificates curl git tini tzdata \
    && rm -rf /var/lib/apt/lists/*

ARG CODEX_VERSION=latest
RUN npm install -g "@openai/codex@${CODEX_VERSION}" && npm cache clean --force

SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN curl -fsSL https://antigravity.google/cli/install.sh | bash \
    && if [ -x /root/.local/bin/agy ]; then ln -sf /root/.local/bin/agy /usr/local/bin/agy; fi

ENV PATH="/root/.local/bin:${PATH}"
RUN codex --version && command -v agy

WORKDIR /app
COPY package.json config.example.json ./
COPY src/ ./src/
RUN chmod +x /app/src/cli.js \
    && ln -sf /app/src/cli.js /usr/local/bin/quota-opener \
    && mkdir -p /config

ENV TZ="Asia/Shanghai" CONFIG_PATH="/config/config.json" CODEX_HOME="/root/.codex"
VOLUME ["/config", "/root/.codex", "/root/.gemini"]

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["node", "/app/src/cli.js"]
