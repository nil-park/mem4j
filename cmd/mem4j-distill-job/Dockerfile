# Build from the repository root: docker build -f cmd/mem4j-distill-job/Dockerfile .
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal internal
COPY cmd/mem4j-distill-job cmd/mem4j-distill-job
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /mem4j-distill-job ./cmd/mem4j-distill-job

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mem4j-distill-job /mem4j-distill-job
ENTRYPOINT ["/mem4j-distill-job"]
