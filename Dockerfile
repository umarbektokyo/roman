# syntax=docker/dockerfile:1
FROM golang:1.26-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/wasm/fullres.wasm ./cmd/romanwasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/wasm/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/roman ./cmd/roman && mkdir -p /out/data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/roman /roman
COPY --from=build --chown=65534:65534 /out/data /data
USER 65534:65534
ENV DATA_DIR=/data ADDR=:8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD ["/roman", "-healthcheck"]
ENTRYPOINT ["/roman"]
