# Image of chassis-demo. The build context is the repo root: the example
# resolves the chassis modules from this repository (replace in go.mod).
#
#   docker build -f examples/chassis-demo/Dockerfile --build-arg VERSION=1.0.0 \
#     -t registry-vmaps-devops.vtii.vn/hieubv/chassis-demo:1.0.0 .
#
# Serve:    docker run ... chassis-demo --config /etc/chassis-demo/config.yaml
# Migrate:  docker run ... chassis-demo --config /etc/chassis-demo/config.yaml migrate up

FROM golang:1.26-alpine AS build
WORKDIR /src
# Each module of the example, go.mod first so the download layer is cached.
COPY go.mod go.sum ./
COPY database/sqldb/go.mod database/sqldb/go.sum database/sqldb/
COPY database/redb/go.mod database/redb/go.sum database/redb/
COPY observability/go.mod observability/go.sum observability/
COPY examples/chassis-demo/go.mod examples/chassis-demo/go.sum examples/chassis-demo/
# go.work of the repo lists modules the image does not need.
ENV GOWORK=off CGO_ENABLED=0
RUN cd examples/chassis-demo && go mod download
COPY . .
ARG VERSION=dev
RUN cd examples/chassis-demo && \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/chassis-demo .

# No shell, no package manager, runs as uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/chassis-demo /chassis-demo
# Local run manifest; Kubernetes mounts its own at /etc/chassis-demo.
COPY examples/chassis-demo/config.yaml /etc/chassis-demo/config.yaml
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/chassis-demo", "--config", "/etc/chassis-demo/config.yaml"]
