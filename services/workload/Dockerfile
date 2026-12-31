# 阶段 1 Dockerfile 模板；构建上下文为仓库根目录。
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /out/server ./services/workload/cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates git openssh-client
COPY --from=build /out/server /usr/local/bin/server
ENTRYPOINT ["/usr/local/bin/server"]
