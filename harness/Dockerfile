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
  openssh-client \
  openssl \
  qemu-img \
  qemu-system-x86_64 \
  shellcheck \
  xorriso \
  && go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 \
  && ln -sf /root/go/bin/golangci-lint /usr/local/bin/golangci-lint

RUN mkdir -p /opt/flotilla \
  && IMAGE=/opt/flotilla/debian-12-genericcloud-amd64.qcow2 \
  && URL=https://cloud.debian.org/images/cloud/bookworm/20261217-2695/debian-12-genericcloud-amd64-20261217-2695.qcow2 \
  && SUM=13fdbdd402156a8ba32e985c5fdf25288d6be4e0adb24a99ae3201335d0ccc960cdb484dcb9378ed7706cf56f3294bba74a4e81e2def278f3e7881abbd16d368 \
  && touch "$IMAGE" \
  && OK=0 \
  && for attempt in $(seq 1 25); do \
       if echo "$SUM  $IMAGE" | sha512sum -c - >/dev/null 2>&1; then OK=1; break; fi; \
       curl -fsSL --http1.1 --connect-timeout 15 --max-time 900 -C - -o "$IMAGE" "$URL" || true; \
       sleep 2; \
     done \
  && test "$OK" = "1" \
  && echo "$SUM  $IMAGE" | sha512sum -c -

COPY go.mod go.sum /tmp/gomod/
RUN cd /tmp/gomod && go mod download

COPY console/package.json console/package-lock.json /tmp/console/
RUN cd /tmp/console && npm ci --no-audit --no-fund >/dev/null 2>&1 && rm -rf /tmp/console/node_modules

COPY harness/entrypoint.sh /usr/local/bin/flotilla-harness-entrypoint
RUN chmod 0755 /usr/local/bin/flotilla-harness-entrypoint

RUN apk add --no-cache actionlint dpkg

ENTRYPOINT ["/usr/local/bin/flotilla-harness-entrypoint"]
