# Developer-only image. Build via stdin so no local files enter the context.
ARG BASE=karasu:0.6.0
FROM ${BASE}
USER root
RUN sed -i -e 's/^Components: main$/Components: main contrib non-free/' /etc/apt/sources.list.d/debian.sources && \
    apt-get -o Acquire::Retries=3 update && \
    apt-get -o Acquire::Retries=3 install -y --no-install-recommends \
      open-jtalk open-jtalk-mecab-naist-jdic hts-voice-nitech-jp-atr503-m001 fonts-noto-cjk && \
    rm -rf /var/lib/apt/lists/*
ENV TMPDIR=/tmp HOME=/tmp
HEALTHCHECK NONE
USER 10001:10001
ENTRYPOINT ["python","-I","-B","/check/tests/fixtures.py","/clips"]
