FROM golang:1.26.12-alpine3.24 AS build
WORKDIR /src
COPY go.mod ./
COPY . ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /node-bench .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /node-bench /node-bench
USER nonroot:nonroot
ENTRYPOINT ["/node-bench"]
