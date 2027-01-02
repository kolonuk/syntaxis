# SPDX-License-Identifier: GPL-2.0-or-later
# Default sandbox image: a small dev environment. Build:
#   docker build -t syntaxis-sandbox:latest images/sandbox
# Supply your own image by setting SYNTAXIS_SANDBOX_IMAGE (it must have a
# non-root user with uid 10001, git, and a POSIX shell; ripgrep and curl are
# used by agent tools; poppler-utils and tesseract-ocr read PDFs and images). Node and Go come from the official images so they are
# current (many tools, including modern MCP servers, need Node 20+).
FROM node:26-bookworm-slim@sha256:5df79989ed685e09f0a98019db4cebfb22fb9df1a53c0161664a011f7ff6b0f1 AS node
FROM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS golang

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates git openssh-client curl wget jq ripgrep build-essential pkg-config \
      python3 python3-pip python3-venv python-is-python3 unzip zip less procps \
      poppler-utils tesseract-ocr tesseract-ocr-eng \
      buildah crun \
    && pip3 install --break-system-packages --no-cache-dir uv \
    && rm -rf /var/lib/apt/lists/*
COPY --from=node /usr/local/ /usr/local/
COPY --from=golang /usr/local/go /usr/local/go
COPY --chmod=755 syntaxis-git-credential /usr/local/bin/syntaxis-git-credential
COPY gitconfig /etc/gitconfig
# building container images without a daemon or any privilege: see docs/configuration.md, Building images in a session
COPY containers.conf storage.conf apt-in-build.conf /etc/containers/
COPY --chmod=755 syntaxis-build /usr/local/bin/syntaxis-build
RUN groupadd --gid 10001 dev && useradd --uid 10001 --gid 10001 --home-dir /home/dev --shell /bin/bash dev \
    && mkdir -p /workspace && chown 10001:10001 /workspace
ENV PATH=/usr/local/go/bin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    HOME=/home/dev GOPATH=/workspace/.go GOCACHE=/tmp/go-build GOTOOLCHAIN=local \
    NPM_CONFIG_CACHE=/tmp/npm PIP_CACHE_DIR=/tmp/pip UV_CACHE_DIR=/tmp/uv PIP_BREAK_SYSTEM_PACKAGES=1 GIT_TERMINAL_PROMPT=0 \
    TMPDIR=/tmp XDG_RUNTIME_DIR=/tmp/xdg-runtime CONTAINERS_STORAGE_CONF=/etc/containers/storage.conf
USER 10001:10001
WORKDIR /workspace
CMD ["sleep", "infinity"]
