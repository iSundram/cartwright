FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -o /out/cartwright ./cmd/cartwright

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/cartwright /usr/local/bin/cartwright
COPY examples ./examples
COPY testdata ./testdata
COPY internal/world/fixtures ./internal/world/fixtures
COPY README.md AGENT.md SAFETY.md ./
EXPOSE 8080
ENTRYPOINT ["cartwright"]
CMD ["run", "--input", "examples/weekly_shop.txt", "--out", "traces/demo/run.jsonl", "--terminal"]
