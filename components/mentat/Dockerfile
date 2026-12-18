FROM golang:1.26.12-alpine3.24 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /mentat . && sh copy_go_licenses.sh /licenses .

FROM alpine:3.23
COPY --from=build /mentat /usr/local/bin/mentat
COPY LICENSE /usr/share/doc/mentat/LICENSE
COPY --from=build /licenses /usr/share/doc/mentat/licenses
EXPOSE 2112 2113
ENTRYPOINT ["/usr/local/bin/mentat"]
