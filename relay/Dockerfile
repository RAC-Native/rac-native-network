# The engine's own relay (rac-engine, tools/net_server, docs/online.md 9.12), built unchanged at a fixed commit.
FROM alpine:3.23 AS build
RUN apk add --no-cache cmake g++ git make linux-headers
ARG ENGINE_REPO=https://github.com/RAC-Native/rac-engine.git
ARG ENGINE_COMMIT=e8fcb253db8d76a21ffec9449ec97e425e42659f
WORKDIR /engine
RUN git init -q . && git remote add origin "$ENGINE_REPO" && git fetch -q --depth 1 origin "$ENGINE_COMMIT" && git checkout -q FETCH_HEAD
RUN cmake -S tools/net_server -B /build -DCMAKE_EXE_LINKER_FLAGS=-static && cmake --build /build -j 2

FROM scratch
COPY --from=build /build/rac-net-server /rac-net-server
USER 65532:65532
EXPOSE 47110/udp
ENTRYPOINT ["/rac-net-server"]
CMD ["--relay", "--port", "47110", "--ipv6"]
