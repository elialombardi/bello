FROM golang:1.27.4-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

FROM debian:trixie-slim
WORKDIR /app
RUN install -d -m 0700 -o 65532 -g 65532 /app/comment-images
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/server ./server
USER 65532:65532
EXPOSE 3000
ENTRYPOINT ["/app/server"]
