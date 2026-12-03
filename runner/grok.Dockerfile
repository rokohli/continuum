# Use a build context containing the versioned and verified Linux Grok CLI.
ARG BASE_IMAGE=continuum-coding:local
FROM ${BASE_IMAGE}
ARG GROK_SHA256
COPY --chmod=0555 grok /usr/local/bin/grok
RUN test "$(sha256sum /usr/local/bin/grok | cut -d ' ' -f 1)" = "$GROK_SHA256"
