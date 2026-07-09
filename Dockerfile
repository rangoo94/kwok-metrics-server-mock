FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /metrics-server-mock ./cmd/metrics-server-mock

FROM gcr.io/distroless/static:nonroot
COPY --from=build /metrics-server-mock /metrics-server-mock
EXPOSE 8443 8080
ENTRYPOINT ["/metrics-server-mock"]
