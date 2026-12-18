# syntax=docker/dockerfile:1

# Build on the machine's own platform and cross-compile for the target, so an
# image for another architecture builds at native speed, e.g. with
# docker buildx build --platform linux/amd64 -t roketto .
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src

# Dependencies first, so editing the code does not download them again.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
# The release the image is of, such as 1.2.0, for "roketto version". The
# release workflow passes it; the sources alone carry no tag to tell it from.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/roketto .

# The page is served over plain HTTP; put a reverse proxy in front for HTTPS.
# The binary embeds the page's templates and static files, so all it needs
# besides itself is the CA certificates distroless provides: roketto is a
# client of Z-Library, and verifies the domain's certificate when it signs
# in, searches and downloads over https.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/roketto /roketto
# The licenses travel with the binary: roketto's own, and those of the icons
# it embeds.
COPY LICENSE THIRD_PARTY_NOTICES /usr/share/doc/roketto/
EXPOSE 8080
ENTRYPOINT ["/roketto"]
# Inside a container, localhost is unreachable from outside it, so listen on
# every interface and let the published port decide who reaches the page.
CMD ["serve", "-addr", ":8080"]
# The image has no curl, so roketto asks itself. Its -addr has to match the
# server's.
HEALTHCHECK CMD ["/roketto", "health", "-addr", ":8080"]
