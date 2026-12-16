FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/db-backup-verifier .

# distroless: CA certificates, no shell, runs as non-root
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/db-backup-verifier /usr/local/bin/db-backup-verifier
ENV REPORT_DIR=/tmp/restore-report
ENTRYPOINT ["/usr/local/bin/db-backup-verifier"]
CMD ["run"]
