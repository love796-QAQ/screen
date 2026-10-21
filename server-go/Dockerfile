FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o /out/remote-ops-server ./cmd/server
FROM gcr.io/distroless/static-debian12:nonroot
ENV GODEBUG=x509negativeserial=1
COPY --from=build /out/remote-ops-server /remote-ops-server
COPY web /web
COPY --chown=65532:65532 update-storage /updates
ENV TERMINAL_UPDATE_STORAGE_DIR=/updates
EXPOSE 18080
ENTRYPOINT ["/remote-ops-server"]
