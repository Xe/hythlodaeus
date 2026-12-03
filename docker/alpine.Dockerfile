ARG GO_VERSION=1.27
ARG ALPINE_VERSION=edge
FROM --platform=${BUILDPLATFORM} golang:${GO_VERSION}-alpine AS build

ARG TARGETOS
ARG TARGETARCH
ARG COMPONENT

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN --mount=type=cache,target=/root/.cache GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 go build -gcflags "all=-N -l" -o /app/bin/${COMPONENT} ./cmd/${COMPONENT}

FROM alpine:${ALPINE_VERSION} AS run
WORKDIR /app

ARG COMPONENT

RUN apk -U add ca-certificates mailcap

COPY --from=build /app/bin/${COMPONENT} /app/bin/${COMPONENT}

CMD ["/app/bin/${COMPONENT}"]

LABEL org.opencontainers.image.source="https://git.xeserv.us/techaro/hivemind"