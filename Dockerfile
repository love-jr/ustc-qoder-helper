FROM golang:1.27 AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY helper/static/ helper/static/

FROM source AS ci
CMD ["go", "test", "-race", "-count=1", "-mod=readonly", "./..."]

FROM source AS build
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/ustc-qoder-helper .

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/mskkjxjs/ustc-qoder-helper"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/ustc-qoder-helper /ustc-qoder-helper
ENV DATA_DIR=/data
EXPOSE 52426
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/ustc-qoder-helper", "health"]
ENTRYPOINT ["/ustc-qoder-helper"]
