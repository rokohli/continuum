FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/continuum
COPY package*.json ./
RUN npm ci --omit=dev
COPY agent.ts gateway.mjs antigravity.mjs grok.mjs instructions.mjs ./
USER node
CMD ["node","/opt/continuum/agent.ts"]
