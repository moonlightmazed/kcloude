FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY . .
ARG TARGETARCH
ARG KUBECTL_VERSION=v1.36.5
RUN --mount=type=cache,target=/go/pkg/mod CGO_ENABLED=0 go build -o /tmp/kcloude-agent ./services/agent/cmd/agent
RUN arch="${TARGETARCH:-$(dpkg --print-architecture)}" \
    && curl -fsSL "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${arch}/kubectl" -o /tmp/kubectl \
    && chmod 0755 /tmp/kubectl

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /tmp/kcloude-agent /usr/local/bin/kcloude-agent
COPY --from=build /tmp/kubectl /usr/local/bin/kubectl
ENTRYPOINT ["/usr/local/bin/kcloude-agent"]
