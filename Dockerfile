# syntax=docker/dockerfile:1

# Build the single static binary. Migrations, the API contract, and the time
# zone database are embedded in it, so the final image needs nothing else.
FROM golang:1.27 AS build
WORKDIR /src

# Dependencies first, in their own layer, so editing source does not
# re-download modules.
#
# No BuildKit cache mounts here on purpose: Railway's builder rejects a cache
# mount without a service-specific id, and plain layers build everywhere.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/outreach-hq ./cmd/outreach-hq

# A minimal base: no shell, no package manager, and a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/outreach-hq /outreach-hq

# Fail closed: an image run without APP_ENV behaves as production.
ENV APP_ENV=production
EXPOSE 8080
USER nonroot

ENTRYPOINT ["/outreach-hq"]
# Apply pending migrations, then serve. Override with "serve" or "migrate" to
# run the two steps separately.
CMD ["start"]
