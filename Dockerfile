# The lobby directory: one static binary, no shell, not root.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod ./
COPY main.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/rac-native-network . \
 && mkdir -p /out/data/chats

FROM scratch
COPY --from=build /out/rac-native-network /rac-native-network
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV RNN_DATA=/data
EXPOSE 8470
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["/rac-native-network", "-healthcheck"]
ENTRYPOINT ["/rac-native-network"]
