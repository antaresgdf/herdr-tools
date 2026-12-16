# The machine of make ci-linux (tools/ci.mjs): GitHub's ubuntu-latest as far as
# the tests see it. Not root, as there: root reads files the tests make
# unreadable. /bin is /usr/bin, and gh is in it.
ARG GO
FROM golang:${GO} AS go
FROM node:lts AS node

FROM ubuntu:24.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential ca-certificates curl gh git openssh-client python3 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
COPY --from=node /usr/local/bin /usr/local/bin
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
ENV PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8
USER ubuntu
WORKDIR /home/ubuntu
