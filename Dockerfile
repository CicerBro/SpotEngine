FROM node:26-alpine AS assets
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY vite.config.ts tsconfig.json ./
COPY resources resources
COPY public public
RUN npm run build:assets

FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG RELEASE=development
RUN scripts/build.sh /bin/spotengine

FROM alpine:3.24
RUN apk add --no-cache ca-certificates jpegoptim libavif-apps libcrypto3 libwebp-tools optipng tzdata && addgroup -S spot && adduser -S -G spot spot
WORKDIR /srv
COPY --from=build /bin/spotengine ./app
COPY --from=assets /src/public public
RUN mkdir -p storage/app/cache storage/framework storage/logs && chown -R spot:spot storage
USER spot
ENTRYPOINT ["./app"]
