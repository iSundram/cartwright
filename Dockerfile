FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -o /out/cartwright ./cmd/cartwright \
 && CGO_ENABLED=0 go build -o /out/supplierd ./cmd/supplierd

FROM alpine:3.20
WORKDIR /app
# CA bundle comes from the build stage; no network access is needed here.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/cartwright /usr/local/bin/cartwright
COPY --from=build /out/supplierd /usr/local/bin/supplierd
COPY examples ./examples
COPY testdata ./testdata
COPY internal/world/fixtures ./internal/world/fixtures
COPY README.md AGENT.md SAFETY.md ./
EXPOSE 8080
STOPSIGNAL SIGINT
RUN addgroup -S cartwright && adduser -S -G cartwright cartwright && chown -R cartwright:cartwright /app
USER cartwright
ENTRYPOINT ["cartwright"]
CMD ["run", "--input", "examples/weekly_shop.txt", "--out", "traces/demo/live.jsonl", "--terminal"]
