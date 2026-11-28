# syntax=docker/dockerfile:1

# Build the SPA.
FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Build the server, embedding the SPA. modernc.org/sqlite is pure Go, so the
# binary is static and needs no cgo.
FROM golang:1.27.4-alpine AS server
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /split .

# Alpine rather than scratch so `fly ssh console` has a shell and sqlite3.
FROM alpine:3
RUN apk add --no-cache ca-certificates sqlite tzdata
COPY --from=server /split /usr/local/bin/split
# Runs as root: the existing database on the Fly volume is root-owned.
ENV PORT=8080
EXPOSE 8080
CMD ["split"]
