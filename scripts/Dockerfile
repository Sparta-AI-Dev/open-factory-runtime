# Build from a Linux release archive with docker build -t ofr - < ofr-linux-amd64.tar.gz
FROM alpine:3.22
RUN apk add --no-cache git ca-certificates && mkdir /project && chown 1000:1000 /project
COPY ofr /usr/local/bin/ofr
COPY LICENSE NOTICE THIRD_PARTY_LICENSES.txt /usr/share/doc/ofr/
COPY spec/upstream/LICENSE /usr/share/doc/ofr/spec/upstream/LICENSE
WORKDIR /project
ENV HOME=/tmp
USER 1000:1000
ENTRYPOINT ["ofr"]
