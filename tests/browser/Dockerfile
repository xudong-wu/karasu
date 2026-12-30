# Disposable UI-test image. The app and mock model share only container loopback.
ARG BASE=karasu:0.6.0
FROM ${BASE}
USER root
RUN apt-get -o Acquire::Retries=3 update && \
    apt-get -o Acquire::Retries=3 install -y --no-install-recommends \
      nodejs npm chromium fonts-noto-cjk && \
    rm -rf /var/lib/apt/lists/* && \
    npm install --prefix /opt/checks --ignore-scripts --no-audit --no-fund --save-exact playwright-core@1.56.1 && \
    npm cache clean --force
ENV TMPDIR=/tmp HOME=/tmp KARASU_BIN=/usr/local/bin/karasu NODE_PATH=/opt/checks/node_modules
HEALTHCHECK NONE
USER 10001:10001
ENTRYPOINT ["node","/check/tests/browser.cjs"]
