# The engine's own relay (rac-engine, tools/net_server, docs/online.md 9.12), built unchanged at a fixed commit.
FROM alpine:3.23 AS build
RUN apk add --no-cache cmake g++ git make linux-headers
ARG ENGINE_REPO=https://github.com/RAC-Native/rac-engine.git
ARG ENGINE_COMMIT=95a296d346be5a79242636d0cbc6935e7f995645
WORKDIR /engine
RUN git init -q . && git remote add origin "$ENGINE_REPO" && git fetch -q --depth 1 origin "$ENGINE_COMMIT" && git checkout -q FETCH_HEAD
RUN cmake -S tools/net_server -B /build -DCMAKE_EXE_LINKER_FLAGS=-static && cmake --build /build -j 2

FROM scratch
COPY --from=build /build/rac-net-server /rac-net-server
USER 65532:65532
EXPOSE 47110/udp
ENTRYPOINT ["/rac-net-server"]
CMD ["--relay", "--port", "47110", "--ipv6"]
