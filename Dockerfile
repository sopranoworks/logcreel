# LogCreel in a container (specification §14.4). Used by compose.yaml;
# no image is published.
#
# The binary reports the version "devel" unless one is given:
#
#   docker compose build --build-arg VERSION=1.0.0-rc1

FROM golang:1.26.2 AS build
ARG VERSION=""
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false \
        -ldflags "-s -w${VERSION:+ -X github.com/sopranoworks/logcreel/internal/version.value=$VERSION}" \
        -o /out/logcreel . \
    && mkdir -p /out/state

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/logcreel /usr/local/bin/logcreel
COPY packaging/docker/config.yaml /etc/logcreel/config.yaml
# The usage log's directory, writable by the image's non-root user.
COPY --from=build --chown=nonroot:nonroot /out/state /var/lib/logcreel
USER nonroot
EXPOSE 9514 9515
VOLUME /var/lib/logcreel
ENTRYPOINT ["logcreel", "start", "--config", "/etc/logcreel/config.yaml"]
