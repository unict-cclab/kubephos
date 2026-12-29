FROM node:26.14.0-alpine3.23 AS web

WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend ./
COPY internal/webui/static/styles.css /src/internal/webui/static/styles.css
RUN npm run build
# The licenses of the packages the page ships.
RUN set -eu; \
    npm ls --omit=dev --all --parseable | tail -n +2 | while read -r package; do \
      target="/licenses/npm/${package##*/node_modules/}"; mkdir -p "$target"; \
      find "$package" -maxdepth 1 -type f -iname 'licen[cs]e*' -exec cp {} "$target/" \;; \
      test -n "$(ls "$target")"; \
    done

FROM docker:29.10.2-cli AS dockercli

FROM golang:1.27.5-alpine3.24 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/kubephos ./cmd/kubephos
RUN set -eu; \
    for manifest in plugins/*/plugin.yaml plugins/autoscalers/*/plugin.yaml; do \
      plugin_dir="${manifest%/plugin.yaml}"; \
      plugin_name="${plugin_dir##*/}"; \
      executable=$(sed -n 's/.*executable: *\([a-z0-9-][a-z0-9-]*\).*/\1/p' "${manifest}"); \
      test -n "${executable}"; \
      test -d "cmd/${executable}"; \
      target="/out/plugins/${plugin_name}"; \
      mkdir -p "${target}"; \
      CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${target}/${executable}" "./cmd/${executable}"; \
      cp "${manifest}" "${target}/plugin.yaml"; \
    done
# Standalone VMs run the same benchmark directly through SSH.
RUN cd components/node-bench && mkdir -p /out/node-bench && \
    for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "/out/node-bench/$arch" .; \
    done
RUN set -eu; \
    mkdir -p /out/managed-images; \
    for component in cluster-lens:ClusterLensVersion mon-agent:MonAgentVersion mentat:MentatVersion node-bench:NodeBenchVersion; do \
      name="${component%:*}"; constant="${component#*:}"; \
      version=$(awk -v key="${constant}" '$1 == key && $2 == "=" {gsub(/"/, "", $3); print $3}' internal/managedcomponents/components.go); \
      test -n "${version}"; \
      cp "managed-images/${name}-${version}.tar" /out/managed-images/; \
    done; \
    chmod 0644 /out/managed-images/*.tar
RUN sh scripts/copy_go_licenses.sh /out/licenses ./cmd/...

FROM alpine:3.25

ARG TARGETARCH
RUN apk add --no-cache ca-certificates curl git skopeo tzdata && case "${TARGETARCH}" in amd64) KUBECTL_SHA256=123d8c8844f46b1244c547fffb3c17180c0c26dac9890589fe7e67763298748e; HELM_SHA256=15e041a93a590dce8100f39385cd98c84a765c9e36aeeb9e2dc6ff9e4769e2e0 ;; arm64) KUBECTL_SHA256=9f9d9c44a7b5264515ac9da5991584e2395bd50662e651132337e7b4d0c56f8f; HELM_SHA256=67f58155079ff9ffab98ba5c88daff0ed9b542f3a4732f5dd426dde7dd0f5244 ;; *) exit 1 ;; esac && curl -fsSLo /tmp/kubectl "https://dl.k8s.io/release/v1.36.0/bin/linux/${TARGETARCH}/kubectl" && printf '%s  %s\n' "${KUBECTL_SHA256}" /tmp/kubectl | sha256sum -c - && install -m 0755 /tmp/kubectl /usr/local/bin/kubectl && curl -fsSLo /tmp/helm.tgz "https://get.helm.sh/helm-v3.21.3-linux-${TARGETARCH}.tar.gz" && printf '%s  %s\n' "${HELM_SHA256}" /tmp/helm.tgz | sha256sum -c - && tar -xzf /tmp/helm.tgz -C /tmp && install -m 0755 "/tmp/linux-${TARGETARCH}/helm" /usr/local/bin/helm && for tool in helm kubectl docker-cli; do install -D -m 0644 "/tmp/linux-${TARGETARCH}/LICENSE" "/usr/share/doc/kubephos/licenses/${tool}/LICENSE"; done && rm -rf /tmp/kubectl /tmp/helm.tgz "/tmp/linux-${TARGETARCH}" && addgroup -S -g 10001 kubephos && adduser -S -D -H -u 10001 -G kubephos kubephos && mkdir -p /var/lib/kubephos && chown 10001:10001 /var/lib/kubephos
COPY --from=build /out/kubephos /usr/local/bin/kubephos
COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /out/plugins /opt/kubephos/plugins
COPY --from=build /out/managed-images /opt/kubephos/managed-images
COPY --from=build /out/node-bench /opt/kubephos/node-bench
COPY catalog/applications /opt/kubephos/catalog/applications
COPY migrations /opt/kubephos/migrations
COPY --from=web /src/frontend/dist /opt/kubephos/web
COPY LICENSE THIRD_PARTY_NOTICES.md /usr/share/doc/kubephos/
COPY licenses /usr/share/doc/kubephos/licenses
COPY --from=build /out/licenses /usr/share/doc/kubephos/licenses
COPY --from=web /licenses /usr/share/doc/kubephos/licenses
# Checkouts made with a restrictive umask must still be readable by the runtime user.
RUN find /opt/kubephos /usr/share/doc/kubephos -type d -exec chmod 0755 {} + && \
    find /opt/kubephos /usr/share/doc/kubephos -type f -exec chmod 0644 {} + && \
    find /opt/kubephos/plugins -type f ! -name '*.yaml' -exec chmod 0755 {} + && \
    chmod 0755 /opt/kubephos/node-bench/amd64 /opt/kubephos/node-bench/arm64
# Lets update.sh and make build recognize the builds a newer one replaced.
LABEL io.kubephos.component=platform
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/kubephos"]
CMD ["serve"]
