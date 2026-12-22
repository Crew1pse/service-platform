FROM golang:1.24.12-alpine AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go vet ./... && go test ./... && CGO_ENABLED=0 go build -buildvcs=false -mod=readonly -trimpath -o /api .
FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /api /api
USER 65534
EXPOSE 8080
ENTRYPOINT ["/api"]
