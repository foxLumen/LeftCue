FROM --platform=$BUILDPLATFORM node:24-alpine AS ui
WORKDIR /ui
COPY web/package*.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/ ./
RUN npm run build && npm prune --omit=dev --ignore-scripts --no-fund --no-audit && \
    mkdir /notices && find node_modules -type f \( -iname 'license*' -o -iname 'notice*' -o -path '*/licenses/*' \) \
    -exec sh -ec 'for f do mkdir -p "/notices/$(dirname "$f")"; cp "$f" "/notices/$f"; done' sh {} +

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /ui/dist/static/ web/dist/static/
# Collect the project's and linked modules' license texts in both the
# public source archive and the development checkout.
RUN set -eu; mkdir -p /licenses/go /mount/data /mount/sessions; chmod 1777 /mount/data; touch /mount/data/.keep; \
    if [ -f LICENSE ]; then cp LICENSE THIRD_PARTY_NOTICES.md /licenses/; \
    else cp scripts/public/LICENSE scripts/public/THIRD_PARTY_NOTICES.md /licenses/; fi; \
    cp /usr/local/go/LICENSE /licenses/go/LICENSE; \
    cd /go/pkg/mod; find . -type f \( -iname 'license*' -o -iname 'copying*' -o -iname 'notice*' \) \
    -exec sh -ec 'for f do mkdir -p "/licenses/go/$(dirname "$f")"; cp "$f" "/licenses/go/$f"; done' sh {} +
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags timetzdata \
    -ldflags="-s -w -X main.containerImage=yes" -o /leftcue ./cmd/leftcue

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/foxLumen/LeftCue" \
      org.opencontainers.image.licenses="MIT"
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /licenses/ /licenses/
COPY --from=ui /notices/ /licenses/web/
COPY --from=builder /mount/ /
COPY --from=builder /leftcue /leftcue
ENV HOME=/sessions XDG_CONFIG_HOME=/data TZ=UTC LEFTCUE_DEVICE_NAME=Docker
USER 1000:1000
EXPOSE 18426
ENTRYPOINT ["/leftcue"]
CMD ["-price-sync"]
