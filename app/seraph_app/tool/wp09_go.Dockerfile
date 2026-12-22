FROM --platform=$BUILDPLATFORM golang:1.27.4 AS build
WORKDIR /src
COPY . .

ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p=2 -o /out/ \
    ./api-gateway ./spaces ./file-provider-dir

FROM --platform=$BUILDPLATFORM alpine AS mime
RUN apk add mailcap

FROM gcr.io/distroless/cc-debian13
COPY --from=mime /etc/mime.types /etc/mime.types
COPY --from=build /out/ /bin/
CMD ["api-gateway"]
