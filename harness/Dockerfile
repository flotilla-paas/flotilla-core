FROM docker:29-dind@sha256:2e5afaf0dca61bfd7da2939d4d446772b9fdcd2f9da0d18a4613d4a454dfb30c

ENV DOCKER_HOST=unix:///var/run/docker.sock
ENV GOTOOLCHAIN=local
ENV PATH="/root/go/bin:${PATH}"

RUN apk add --no-cache \
  bash \
  ca-certificates \
  chromium \
  curl \
  git \
  go \
  jq \
  nodejs \
  npm \
  nginx \
  openssl \
  shellcheck \
  && go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 \
  && ln -sf /root/go/bin/golangci-lint /usr/local/bin/golangci-lint

COPY go.mod go.sum /tmp/gomod/
RUN cd /tmp/gomod && go mod download

COPY console/package.json console/package-lock.json /tmp/console/
RUN cd /tmp/console && npm ci --no-audit --no-fund >/dev/null 2>&1 && rm -rf /tmp/console/node_modules

COPY harness/entrypoint.sh /usr/local/bin/flotilla-harness-entrypoint
RUN chmod 0755 /usr/local/bin/flotilla-harness-entrypoint

ENTRYPOINT ["/usr/local/bin/flotilla-harness-entrypoint"]
