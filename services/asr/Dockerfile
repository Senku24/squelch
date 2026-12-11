# syntax=docker/dockerfile:1.7
# Squelch Python workers: ASR + attribution (default command) and, with a command override,
# the WP10 events worker. Build context is the repo root (needs data/ and services/asr/).
FROM python:3.14-slim AS base

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    SQUELCH_DATA_DIR=/app/data \
    ASR_MODEL_DIR=/models \
    HF_HOME=/models/hf \
    ASR_OPS_ADDR=:9115

# ffmpeg decodes Ogg Opus transmissions to 16 kHz PCM; tini reaps children and forwards signals.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ffmpeg tini \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /app/services/asr

# Dependencies first for layer caching: install from pyproject with an empty package stub.
COPY services/asr/pyproject.toml ./
RUN mkdir -p squelch_asr && touch squelch_asr/__init__.py \
 && pip install . \
 && pip uninstall -y squelch-asr \
 && rm -rf squelch_asr build *.egg-info

COPY data/ /app/data/
COPY services/asr/ ./
RUN pip install --no-deps . && python -m compileall -q squelch_asr

RUN useradd --system --uid 10015 --home-dir /app --shell /usr/sbin/nologin squelch \
 && mkdir -p /models && chown squelch /models
USER squelch

VOLUME ["/models"]
EXPOSE 9115

HEALTHCHECK --interval=10s --timeout=3s --start-period=120s --retries=6 \
  CMD python -c "import os,urllib.request,sys; a=os.environ.get('ASR_OPS_ADDR',':9115').rsplit(':',1)[-1]; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:'+a+'/readyz',timeout=2).status==200 else 1)"

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["python", "-m", "squelch_asr"]
