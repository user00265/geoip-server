# Stage 1: Build the Go application
FROM golang:1.27-alpine AS builder

# Set build arguments for version info
ARG BUILD_VERSION=dev
ARG GIT_COMMIT=unknown

# Set working directory inside the container
WORKDIR /app

# Copy go.mod and go.sum files
COPY go.mod go.sum ./

# Download dependencies. This step is cached if go.mod/go.sum don't change.
RUN CGO_ENABLED=0 go mod download

# Copy the source code
COPY . .

# Build the main application binary
# -ldflags to embed version info and strip debug symbols (-s -w) for smaller binary
# Output binary to /geoip-server for easy copying in the next stage
RUN CGO_ENABLED=0 go build \
    -ldflags "-s -w \
      -X 'github.com/user00265/geoip-server/version.BuildVersion=${BUILD_VERSION}' \
      -X 'github.com/user00265/geoip-server/version.GitCommit=${GIT_COMMIT}'" \
    -o /geoip-server ./

# Stage the database directories. The server resolves its relative "db" path
# against WORKDIR, so these have to land in /app/db — creating them at /db
# leaves the app writing into a root-owned /app and crash-looping on startup.
RUN mkdir -p /staging/db/v1 /staging/db/v2

# Stage 2: Hardened runtime image
# Chainguard static: zero known CVEs, rebuilt nightly, non-root by default,
# includes CA certificates for HTTPS. No shell, no package manager.
FROM cgr.dev/chainguard/static:latest

# Set working directory for the application
WORKDIR /app

# Copy the built executable from the builder stage
COPY --from=builder /geoip-server /app/geoip-server

# Copy the database directories, owned by the runtime user (UID 65532).
COPY --from=builder --chown=65532:65532 /staging/db /app/db

# Expose the web port
EXPOSE 7502

# Define the HEALTHCHECK using the binary's subcommand, which probes /health.
HEALTHCHECK --start-period=60s --interval=60s --timeout=5s --retries=3 \
  CMD ["/app/geoip-server", "healthcheck"]

# Set the entry point to run our application
ENTRYPOINT ["/app/geoip-server"]
