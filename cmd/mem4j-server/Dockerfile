# Build from the repository root: docker build -f cmd/mem4j-server/Dockerfile .
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal internal
COPY cmd/mem4j-server cmd/mem4j-server
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /mem4j-server ./cmd/mem4j-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mem4j-server /mem4j-server
ENTRYPOINT ["/mem4j-server"]
