FROM golang:1.26.12-alpine3.24 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /mon-agent . && sh copy_go_licenses.sh /licenses .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /mon-agent /mon-agent
COPY --from=build /licenses /usr/share/doc/mon-agent/licenses
USER nonroot:nonroot
ENTRYPOINT ["/mon-agent"]
