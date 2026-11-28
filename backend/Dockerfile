FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/continuum-api .
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata poppler-utils
COPY --from=build /out/continuum-api /usr/local/bin/continuum-api
USER 1000
ENTRYPOINT ["/usr/local/bin/continuum-api"]
