FROM golang:1.26.3-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /desk ./cmd/desk && \
    CGO_ENABLED=0 go build -trimpath -o /seed-demo ./cmd/seed-demo && \
    CGO_ENABLED=0 go build -trimpath -o /seed ./cmd/seed && \
    CGO_ENABLED=0 go build -trimpath -o /profile-summary ./cmd/profile-summary

FROM debian:bookworm-slim
COPY --from=build /desk /usr/local/bin/desk
COPY --from=build /seed-demo /usr/local/bin/seed-demo
COPY --from=build /seed /usr/local/bin/seed
COPY --from=build /profile-summary /usr/local/bin/profile-summary
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/desk"]
