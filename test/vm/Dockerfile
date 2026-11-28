# The test VM harness: QEMU, the firmware, TPM emulator, SSH and the Go toolchain the suite copies
# into guests. Build and run it with ./vm.sh; nothing here is installed on the host.
FROM golang:1.27 AS go
FROM node:22-bookworm-slim AS node

FROM debian:12-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
		bash ca-certificates curl git iproute2 jq openssh-client procps python3 util-linux \
		qemu-system-x86 qemu-utils cloud-image-utils genisoimage ovmf swtpm socat \
	&& rm -rf /var/lib/apt/lists/*
RUN git config --system safe.directory /repo
COPY --from=go /usr/local/go /usr/local/go
# Node, and the browser the web tests drive (the version is the one in web/package-lock.json)
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
	&& ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx
ARG PLAYWRIGHT_VERSION=1.65.1
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/pw-browsers
RUN npm install -g --silent playwright@${PLAYWRIGHT_VERSION} && playwright install --with-deps chromium \
	&& rm -rf /var/lib/apt/lists/* /root/.npm
ENV SYX_GO_SDK=/usr/local/go \
	SYX_VM_HOME=/data \
	SYX_REPO=/repo \
	HOME=/data/home
WORKDIR /repo
