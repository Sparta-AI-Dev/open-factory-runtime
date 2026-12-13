FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /ofr ./cmd/ofr
FROM alpine:3.22
RUN apk add --no-cache git ca-certificates && mkdir /data /project && chown 1000:1000 /data /project
COPY --from=build /ofr /usr/local/bin/ofr
WORKDIR /project
ENV HOME=/tmp
USER 1000:1000
ENTRYPOINT ["ofr"]
