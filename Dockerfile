FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/reprise ./cmd/reprise \
    && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/reprise /usr/local/bin/reprise
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV REPRISE_ADDR=0.0.0.0:8080 \
    REPRISE_DB=/data/reprise.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["reprise"]
CMD ["serve"]
