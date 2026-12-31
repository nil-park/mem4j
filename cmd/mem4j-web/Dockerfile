# Build from the repository root:
# docker build -f cmd/mem4j-web/Dockerfile --build-arg COMMIT="$(git rev-parse --short HEAD)" .
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal internal
COPY cmd/mem4j-web cmd/mem4j-web
ARG COMMIT
RUN test -n "$COMMIT"
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.commit=$COMMIT" -o /mem4j-web ./cmd/mem4j-web

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mem4j-web /mem4j-web
ENTRYPOINT ["/mem4j-web"]
