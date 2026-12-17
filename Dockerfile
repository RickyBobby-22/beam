# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS agent-builder
WORKDIR /src
COPY agent/ agent/
COPY installer/ installer/
RUN cd /src/agent && \
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o /out/beam-agent.exe . && \
    CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o /out/beam-agent-linux-amd64 . && \
    CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o /out/beam-agent-linux-arm64 . && \
    cd /src/installer && \
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o /out/BeamSetup.exe .

FROM node:22-alpine AS assets-builder
RUN apk add --no-cache bash curl ca-certificates unzip coreutils
WORKDIR /src
COPY web/ web/
COPY hub/fetch-shell-static.sh hub/
COPY setup/ setup/
ARG BEAM_ENGINE_RELEASE=latest
RUN mkdir -p hub/files && \
    bash web/build.sh && \
    bash hub/fetch-shell-static.sh && \
    bash setup/build.sh && \
    if [ "$BEAM_ENGINE_RELEASE" != "skip" ]; then \
      base="https://github.com/RickyBobby-22/beam/releases"; \
      url="$base/latest/download"; \
      [ "$BEAM_ENGINE_RELEASE" != "latest" ] && url="$base/download/$BEAM_ENGINE_RELEASE"; \
      curl -fsSL "$url/beam-engine.exe" -o hub/files/beam-engine.exe && \
      curl -fsSL "$url/SHA256SUMS.txt" -o /tmp/SHA256SUMS.txt && \
      grep ' beam-engine\.exe$' /tmp/SHA256SUMS.txt | (cd hub/files && sha256sum -c -) && \
      rm -f /tmp/SHA256SUMS.txt; \
    fi

FROM node:22-alpine AS runtime
RUN addgroup -S beam && adduser -S beam -G beam && \
    mkdir -p /opt/beam/app /opt/beam/data && \
    chown -R beam:beam /opt/beam
WORKDIR /opt/beam/app

COPY hub/beam-hub.js hub/
COPY hub/ps5-static/ hub/ps5-static/
COPY hub/shell-static/ hub/shell-static/
COPY engine/web/ engine/web/
COPY setup/install-linux.sh setup/install-linux.sh
COPY --from=assets-builder /src/web/dist/ web/dist/
COPY --from=assets-builder /src/hub/shell-static/vendor/ hub/shell-static/vendor/
COPY --from=assets-builder /src/hub/files/ hub/files/
COPY --from=agent-builder /out/ hub/files/

RUN chown -R beam:beam /opt/beam/app
USER beam

ENV BEAM_BIND=0.0.0.0 \
    BEAM_PORT=8183 \
    BEAM_DATA=/opt/beam/data \
    BEAM_WEB=/opt/beam/app/web/dist \
    BEAM_SHELL_STATIC=/opt/beam/app/hub/shell-static \
    BEAM_PS5_STATIC=/opt/beam/app/hub/ps5-static \
    BEAM_ENGINE_WEB=/opt/beam/app/engine/web \
    BEAM_FILES=/opt/beam/app/hub/files

EXPOSE 8183
VOLUME ["/opt/beam/data"]

CMD ["node", "/opt/beam/app/hub/beam-hub.js"]
