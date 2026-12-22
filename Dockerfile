# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY templates/ templates/
COPY static/ static/
COPY migrations/ migrations/
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -o /microblog . && mkdir /state

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /microblog /microblog
COPY --from=builder --chown=10001:10001 /state /data
COPY licenses /licenses
COPY NOTICE LICENSE /
USER 10001:10001
ENV MICROBLOG_BIND=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["/microblog", "-data", "/data/site"]
