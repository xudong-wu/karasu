# The runtime uses only files selected by .dockerignore. Never COPY a home
# directory, a local model, settings, credentials, a database or an SSH key.
ARG SPEECH_BASE=speech-whisper-cpp
ARG OCR_BASE=ocr-cpu
ARG PIP_INDEX_URL=https://pypi.org/simple
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
ARG GOPROXY=https://proxy.golang.org
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOTELEMETRY=off
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY worker/ worker/
COPY web/ web/
RUN --network=none --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go test -mod=readonly ./... && \
    go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o /out/karasu ./cmd/karasu && \
    /out/karasu -version

FROM denoland/deno:bin@sha256:dcadea25f8b10026c9242f00d966e51563ef3adaee5d25cc9d2ae416835980c6 AS javascript

FROM python:3.12-slim-bookworm@sha256:632b142d1919e68b62ff253ce73cec78dc0ea7ae7809f096f50e36311ac3d0b2 AS speech-engine
ARG DEBIAN_MIRROR=https://deb.debian.org
RUN sed -i "s|http://deb.debian.org|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources && \
    apt-get -o Acquire::Retries=3 update && \
    apt-get -o Acquire::Retries=3 install -y --no-install-recommends g++ make cmake
WORKDIR /build
ADD --checksum=sha256:7ab15dc88022d2425ad94dcffd8abbf1b6d7018089b4e48d6b40780738e0b445 https://codeload.github.com/ggml-org/whisper.cpp/tar.gz/refs/tags/v1.9.6 engine.tar.gz
RUN --network=none tar xzf engine.tar.gz --strip-components=1 && \
    cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
      -DGGML_NATIVE=OFF -DWHISPER_BUILD_TESTS=OFF -DWHISPER_BUILD_SERVER=OFF && \
    cmake --build build --target whisper-cli -j"$(nproc)" && strip build/bin/whisper-cli

FROM scratch AS speech-models
ARG MODEL_HOST=https://huggingface.co
ADD --chmod=0444 --checksum=sha256:394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2 ${MODEL_HOST}/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/ggml-large-v3-turbo-q5_0.bin /models/whisper.bin
ADD --chmod=0444 --checksum=sha256:2aa269b785eeb53a82983a20501ddf7c1d9c48e33ab63a41391ac6c9f7fb6987 ${MODEL_HOST}/ggml-org/whisper-vad/resolve/9ffd54a1e1ee413ddf265af9913beaf518d1639b/ggml-silero-v6.2.0.bin /models/silero.bin

FROM python:3.12-slim-bookworm@sha256:632b142d1919e68b62ff253ce73cec78dc0ea7ae7809f096f50e36311ac3d0b2 AS pybase
ARG DEBIAN_MIRROR=https://deb.debian.org
ARG PIP_INDEX_URL=https://pypi.org/simple
ENV LANG=C.UTF-8 PYTHONDONTWRITEBYTECODE=1 PIP_DISABLE_PIP_VERSION_CHECK=1
RUN sed -i "s|http://deb.debian.org|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources && \
    apt-get -o Acquire::Retries=3 update && \
    apt-get -o Acquire::Retries=3 install -y --no-install-recommends libgomp1 ca-certificates && \
    rm -rf /var/lib/apt/lists/* /usr/share/man/* /usr/share/locale/* && \
    find /usr/share/doc -depth -type f ! -name copyright -delete && \
    find /usr/share/doc -depth -type d -empty -delete && \
    groupadd -g 10001 karasu && useradd -M -u 10001 -g 10001 -d /data -s /usr/sbin/nologin karasu

# Speech inference. The baseline recognizer needs no Python ML packages.
FROM pybase AS speech-whisper-cpp
COPY --from=speech-models /models/ /opt/karasu/speech/
COPY --from=speech-engine /build/build/bin/whisper-cli /usr/local/bin/
COPY --from=speech-engine /build/LICENSE /opt/karasu/licenses/whisper.cpp.txt
COPY --chmod=0444 docker/speech-licenses.txt /opt/karasu/licenses/
RUN --network=none whisper-cli --help >/dev/null 2>&1

FROM pybase AS speech-faster-whisper
ARG PIP_INDEX_URL
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/common.txt,target=/tmp/req/common.txt \
    --mount=type=bind,source=docker/ml.txt,target=/tmp/req/ml.txt \
    --mount=type=bind,source=docker/av.txt,target=/tmp/req/av.txt \
    --mount=type=bind,source=docker/ort-common.txt,target=/tmp/req/ort-common.txt \
    --mount=type=bind,source=docker/ort-cpu.txt,target=/tmp/req/ort-cpu.txt \
    --mount=type=bind,source=docker/faster.txt,target=/tmp/req/faster.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 90 --retries 4 \
      -r /tmp/req/common.txt -r /tmp/req/ml.txt -r /tmp/req/av.txt \
      -r /tmp/req/ort-common.txt -r /tmp/req/ort-cpu.txt -r /tmp/req/faster.txt && \
    python -m pip check && \
    rm -rf /usr/local/lib/python3.12/site-packages/numpy/tests /usr/local/lib/python3.12/site-packages/numpy/_core/include && \
    find /usr/local/lib/python3.12/site-packages -name '*.pyi' -delete
ENV HF_HUB_OFFLINE=1
RUN --network=none python -I -c "from faster_whisper import WhisperModel"

# CUDA runtime shared by the two optional Linux AMD64 service builds.
FROM pybase AS cuda-libs
ARG PIP_INDEX_URL
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/cuda.txt,target=/tmp/req/cuda.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 120 --retries 4 -r /tmp/req/cuda.txt && \
    python -m pip check && \
    rm -rf /usr/local/lib/python3.12/site-packages/nvidia/*/include && \
    mkdir -p /opt/cuda-pkg && \
    mv /usr/local/lib/python3.12/site-packages/nvidia /usr/local/lib/python3.12/site-packages/nvidia_*.dist-info /opt/cuda-pkg/
FROM speech-faster-whisper AS speech-cuda
COPY --from=cuda-libs /opt/cuda-pkg/ /usr/local/lib/python3.12/site-packages/
RUN --network=none python -I -c 'import sysconfig, pathlib; libs=pathlib.Path(sysconfig.get_path("purelib"))/"nvidia"; print(*sorted(libs.glob("*/lib")),sep="\n")' > /etc/ld.so.conf.d/karasu.conf && ldconfig

# OCR inference. CPU and CUDA use the same checksum-verified Japanese models.
FROM pybase AS ocr-common
ARG PIP_INDEX_URL
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/common.txt,target=/tmp/req/common.txt \
    --mount=type=bind,source=docker/vision.txt,target=/tmp/req/vision.txt \
    --mount=type=bind,source=docker/ml.txt,target=/tmp/req/ml.txt \
    --mount=type=bind,source=docker/ort-common.txt,target=/tmp/req/ort-common.txt \
    --mount=type=bind,source=docker/ocr.txt,target=/tmp/req/ocr.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 90 --retries 4 \
      -r /tmp/req/common.txt -r /tmp/req/vision.txt -r /tmp/req/ml.txt \
      -r /tmp/req/ort-common.txt -r /tmp/req/ocr.txt && \
    python -m pip check && \
    rm -rf /usr/local/lib/python3.12/site-packages/cv2/data \
           /usr/local/lib/python3.12/site-packages/numpy/tests \
           /usr/local/lib/python3.12/site-packages/numpy/_core/include && \
    find /usr/local/lib/python3.12/site-packages -name '*.pyi' -delete
FROM ocr-common AS ocr-cpu
ARG PIP_INDEX_URL
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/ort-cpu.txt,target=/tmp/req/ort-cpu.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 90 --retries 4 -r /tmp/req/ort-cpu.txt && \
    python -m pip check && \
    find /usr/local/lib/python3.12/site-packages/onnxruntime -name '*.pyi' -delete
RUN --mount=type=bind,source=docker/prepare_ocr.py,target=/tmp/req/prepare_ocr.py \
    python -I /tmp/req/prepare_ocr.py
RUN --network=none --mount=type=bind,source=docker/prepare_ocr.py,target=/tmp/req/prepare_ocr.py \
    python -I /tmp/req/prepare_ocr.py --verify

FROM ocr-common AS ocr-cuda
ARG PIP_INDEX_URL
COPY --from=cuda-libs /opt/cuda-pkg/ /usr/local/lib/python3.12/site-packages/
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/ocr-cuda.txt,target=/tmp/req/ocr-cuda.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 120 --retries 4 -r /tmp/req/ocr-cuda.txt && \
    python -m pip check && \
    rm -rf /usr/local/lib/python3.12/site-packages/nvidia/*/include \
           /usr/local/lib/python3.12/site-packages/sympy/testing \
           /usr/local/lib/python3.12/site-packages/sympy/*/tests \
           /usr/local/lib/python3.12/site-packages/sympy/*/*/tests && \
    find /usr/local/lib/python3.12/site-packages -name '*.pyi' -delete
RUN --network=none python -I -c 'import sysconfig, pathlib; libs=pathlib.Path(sysconfig.get_path("purelib"))/"nvidia"; print(*sorted(libs.glob("*/lib")),sep="\n")' > /etc/ld.so.conf.d/karasu.conf && ldconfig
COPY --from=ocr-cpu /usr/local/lib/python3.12/site-packages/rapidocr/models/ /usr/local/lib/python3.12/site-packages/rapidocr/models/
RUN --network=none --mount=type=bind,source=docker/prepare_ocr.py,target=/tmp/req/prepare_ocr.py \
    python -I /tmp/req/prepare_ocr.py --verify

FROM ${SPEECH_BASE} AS speech
RUN install -d -m 0755 -o 10001 -g 10001 /ipc/run && install -d -m 0555 /opt/karasu /opt/karasu/licenses && \
    rm -rf /usr/local/lib/python3.12/ensurepip /usr/local/lib/python3.12/site-packages/pip* /usr/local/bin/pip*
COPY --chmod=0444 THIRD_PARTY_NOTICES.md /opt/karasu/licenses/
COPY --chmod=0444 ml/service.py ml/recognizers.py /opt/karasu/
ENV HOME=/tmp
USER 10001:10001
WORKDIR /opt/karasu
HEALTHCHECK --interval=15s --timeout=4s --start-period=20s --start-interval=1s --retries=3 CMD ["python","-I","/opt/karasu/service.py","speech","--check"]
ENTRYPOINT ["python","-I","/opt/karasu/service.py","speech"]

FROM ${OCR_BASE} AS ocr
RUN install -d -m 0755 -o 10001 -g 10001 /ipc/run && install -d -m 0555 /opt/karasu /opt/karasu/licenses && \
    rm -rf /usr/local/lib/python3.12/ensurepip /usr/local/lib/python3.12/site-packages/pip* /usr/local/bin/pip*
COPY --chmod=0444 THIRD_PARTY_NOTICES.md /opt/karasu/licenses/
COPY --chmod=0444 ml/service.py ml/ocr.py /opt/karasu/
ENV HOME=/tmp
USER 10001:10001
WORKDIR /opt/karasu
HEALTHCHECK --interval=15s --timeout=4s --start-period=30s --start-interval=1s --retries=3 CMD ["python","-I","/opt/karasu/service.py","ocr","--check"]
ENTRYPOINT ["python","-I","/opt/karasu/service.py","ocr"]

# The reader has media decoders and the language tokenizer. Inference weights
# and runtimes stay in the task-specific images above.
FROM pybase AS reader-deps
ARG PIP_INDEX_URL
RUN --mount=type=cache,target=/root/.cache/pip \
    --mount=type=bind,source=docker/common.txt,target=/tmp/req/common.txt \
    --mount=type=bind,source=docker/av.txt,target=/tmp/req/av.txt \
    --mount=type=bind,source=docker/requirements.txt,target=/tmp/req/requirements.txt \
    python -m pip install --require-hashes --no-compile --only-binary=:all: \
      --timeout 90 --retries 4 \
      -r /tmp/req/common.txt -r /tmp/req/av.txt -r /tmp/req/requirements.txt && \
    python -m pip check && \
    ln -sf "$(python -I -c 'import imageio_ffmpeg; print(imageio_ffmpeg.get_ffmpeg_exe())')" /usr/local/bin/ffmpeg && \
    rm -rf /usr/local/lib/python3.12/site-packages/numpy/tests \
           /usr/local/lib/python3.12/site-packages/numpy/_core/include \
           /usr/local/lib/python3.12/ensurepip \
           /usr/local/lib/python3.12/site-packages/pip* \
           /usr/local/bin/pip* && \
    find /usr/local/lib/python3.12/site-packages -name '*.pyi' -delete
COPY --from=javascript /deno /usr/local/bin/deno
RUN --network=none deno --version && yt-dlp --version && ffmpeg -version >/dev/null

FROM reader-deps AS karasu
RUN --network=none --mount=type=bind,source=worker,target=/check/worker \
    --mount=type=bind,source=ml,target=/check/ml \
    --mount=type=bind,source=tests,target=/check/tests \
    python -I -B /check/tests/recognition.py && python -I -B /check/tests/inference.py
RUN install -d -m 0700 -o 10001 -g 10001 /data /data/private /data/jobs
COPY --from=builder /out/karasu /usr/local/bin/karasu
COPY --chmod=0444 THIRD_PARTY_NOTICES.md /opt/karasu/licenses/
COPY --chmod=0444 addon/install_bridge.py /opt/karasu/addon/
COPY --chmod=0444 addon/bridge/addon.py addon/bridge/ledger.py addon/bridge/manifest.json /opt/karasu/addon/bridge/
RUN chmod 0555 /opt/karasu /opt/karasu/licenses /opt/karasu/addon /opt/karasu/addon/bridge
ENV HOME=/data TMPDIR=/data/jobs KARASU_DATA=/data/private KARASU_CONTAINER=1 KARASU_INTEGRATED=1
USER 10001:10001
WORKDIR /data
RUN --network=none test -r /opt/karasu/addon/install_bridge.py && \
    test -r /opt/karasu/addon/bridge/manifest.json && \
    karasu -version
EXPOSE 8767
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=4s --start-period=5s --retries=3 CMD ["karasu","-healthcheck"]
ENTRYPOINT ["karasu"]
