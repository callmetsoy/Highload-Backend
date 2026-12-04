FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/rest ./cmd/rest \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/click-worker ./cmd/click-worker

FROM alpine:3.21
RUN adduser -D -H -u 10001 app
COPY --from=build /out/rest /usr/local/bin/rest
COPY --from=build /out/click-worker /usr/local/bin/click-worker
USER 10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/rest"]
