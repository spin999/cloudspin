# The image in which applications are built. The base is pinned by digest where getSpin
# knows it. See image.go.
ARG BASE
FROM ${BASE}
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git nftables \
 && rm -rf /var/lib/apt/lists/*
# Corepack provides the pnpm or Yarn version that a project declares.
RUN npm install --global --force --no-fund --no-audit corepack@0.37.0 bun@1.5.0 \
 && corepack enable \
 && rm -rf /root/.npm
RUN mkdir /work /cache && chown 1000:1000 /work /cache
