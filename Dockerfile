FROM node:26.13.1-trixie AS frontend-build
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/index.html frontend/tsconfig.json frontend/vite.config.ts ./
COPY frontend/public ./public
COPY frontend/src ./src
RUN npm run build

FROM golang:1.27.4-trixie AS backend-build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/cmd ./cmd
COPY backend/internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

FROM debian:trixie-slim
WORKDIR /app
RUN install -d -m 0700 -o 65532 -g 65532 /app/comment-images
COPY --from=backend-build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=backend-build /out/server ./server
COPY --from=frontend-build /src/dist ./public
ENV HTTP_PORT=8080 FRONTEND_DIR=/app/public COMMENT_IMAGES_DIR=/app/comment-images
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=4s --start-period=15s CMD ["/app/server", "healthcheck"]
ENTRYPOINT ["/app/server"]
