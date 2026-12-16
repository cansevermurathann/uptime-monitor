# Go SDK and its CA bundle are pinned together; refresh this digest deliberately.
FROM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=linux
COPY go.mod ./
COPY *.go ./
# Git metadata is excluded from the build context. CI records its source SHA
# as an OCI image label instead of inventing binary VCS provenance.
RUN go build -trimpath -buildvcs=false -o /out/uptime-monitor .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/uptime-monitor /uptime-monitor
USER 65532:65532
ENTRYPOINT ["/uptime-monitor"]
CMD ["-help"]
