# Use an isolated build context containing the verified Linux Antigravity CLI binary.
ARG BASE_IMAGE=continuum-coding:local
FROM ${BASE_IMAGE}
ARG AGY_SHA256
COPY --chmod=0555 agy /usr/local/bin/agy
RUN test "$(sha256sum /usr/local/bin/agy | cut -d ' ' -f 1)" = "$AGY_SHA256"
