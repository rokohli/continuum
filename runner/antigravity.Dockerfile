# Use an isolated build context containing the verified Linux Antigravity CLI binary.
ARG BASE_IMAGE=continuum-coding:local
FROM ${BASE_IMAGE}
ARG AGY_SHA256
COPY --chmod=0555 agy /usr/local/bin/agy
RUN test -n "$AGY_SHA256" && printf '%s  /usr/local/bin/agy\n' "$AGY_SHA256" | sha256sum -c -
